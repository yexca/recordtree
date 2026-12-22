package transfer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/mega"
	"github.com/yexca/recordtree/internal/store"
)

// The statuses of downloads and their items.
const (
	statusPlanned     = "planned"
	statusRunning     = "running"
	statusCompleted   = "completed"
	statusFailed      = "failed"
	statusBlocked     = "blocked"
	statusCancelled   = "cancelled"
	statusInterrupted = "interrupted"
)

const (
	notLoggedIn = "MEGA is not logged in. Use Settings or run mega-login."
	recovered   = "Interrupted by application startup recovery; resume to continue the same MEGAcmd download."
)

// Hooks connect a running download to its user. Both are optional.
type Hooks struct {
	// Confirm decides whether to start a download that passed its checks.
	Confirm func(plan *domain.DownloadPlan) bool
	// Output receives what MEGAcmd writes while it runs, one call at a time.
	Output func(chunk string)
}

// Download carries out a request and records the attempt with the outcome of every link. A download
// that a check blocks, the user declines, or MEGAcmd fails is a result, not an error.
//
// When ctx ends during the transfer, MEGAcmd stops, the unfinished links are recorded as
// interrupted, and so is the result. The same happens when the transfer quota is used up or no data
// arrives for a long time, and the message of the result tells which. Stopping MEGAcmd can take ten
// seconds. When ctx ends earlier, the error is that of ctx and nothing is recorded.
func (s *Service) Download(ctx context.Context, request Request, hooks Hooks) (domain.DownloadExecutionResult, error) {
	settings, err := config.Load(s.configPath)
	if err != nil {
		return domain.DownloadExecutionResult{}, err
	}
	plan, err := s.plan(ctx, settings, request)
	if err != nil {
		return domain.DownloadExecutionResult{}, err
	}
	requestJSON, err := formatRequest(request, plan.OutputDir)
	if err != nil {
		return domain.DownloadExecutionResult{}, err
	}
	megaGet, problem, err := check(ctx, settings, plan)
	if err != nil {
		return domain.DownloadExecutionResult{}, err
	}
	if problem != "" {
		return s.recordRefusal(ctx, plan, requestJSON, statusBlocked, problem)
	}
	if hooks.Confirm != nil && !hooks.Confirm(plan) {
		return s.recordRefusal(ctx, plan, requestJSON, statusCancelled, "Cancelled by user.")
	}

	logs := filepath.Join(settings.LogsDir, "downloads")
	for _, folder := range []string{plan.OutputDir, logs} {
		if err := os.MkdirAll(folder, 0o777); err != nil {
			return domain.DownloadExecutionResult{}, fmt.Errorf("create folder: %w", err)
		}
	}
	download := &attempt{service: s, plan: plan, megaGet: megaGet}
	if err := download.create(ctx, requestJSON, logs); err != nil {
		return domain.DownloadExecutionResult{}, err
	}
	log := &outputLog{path: download.logPath, forward: hooks.Output}
	defer log.close()
	return download.run(ctx, log.write)
}

// check finds MEGAcmd and checks the login and the free space. problem says why the download
// cannot start.
func check(ctx context.Context, settings config.Config, plan *domain.DownloadPlan) (megaGet, problem string, err error) {
	megaWhoami, err := mega.FindExecutable(settings.MegaWhoami)
	if err != nil {
		return "", err.Error(), nil
	}
	megaGet, err = mega.FindExecutable(settings.MegaGet)
	if err != nil {
		return "", err.Error(), nil
	}
	login, err := mega.CheckLogin(ctx, megaWhoami)
	if err != nil {
		return "", "", err
	}
	if !login.LoggedIn {
		return "", notLoggedIn, nil
	}
	if *plan.FreeBytesBefore < plan.RequiredBytes {
		return "", fmt.Sprintf("Insufficient disk space: required=%d free=%d", plan.RequiredBytes, *plan.FreeBytesBefore), nil
	}
	return megaGet, "", nil
}

// recordRefusal records a download that does not start.
func (s *Service) recordRefusal(ctx context.Context, plan *domain.DownloadPlan, requestJSON, status, message string) (domain.DownloadExecutionResult, error) {
	download := store.NewDownloadFromPlan(plan, status)
	download.Message, download.RequestJSON = &message, &requestJSON
	result := domain.DownloadExecutionResult{
		RecordGroupID: plan.RecordGroupID, Status: status, OutputDir: plan.OutputDir, Message: &message,
	}
	err := s.db.Write(ctx, func(tx *store.Tx) (err error) {
		result.DownloadID, err = tx.CreateDownload(ctx, download)
		return err
	})
	if err != nil {
		return domain.DownloadExecutionResult{}, err
	}
	return result, nil
}

// attempt is a recorded download. MEGAcmd never runs inside a transaction: each step commits on
// its own, so other writers do not wait and a crash loses only the running link.
type attempt struct {
	service    *Service
	plan       *domain.DownloadPlan
	megaGet    string
	downloadID int64
	logPath    string
	items      []int64 // Ids in the order of plan.SelectedLinks.
	completed  int64
	failed     int64
	exitCode   *int64 // Of the last link.
}

// create records the download with all its links as planned.
func (a *attempt) create(ctx context.Context, requestJSON, logs string) error {
	download := store.NewDownloadFromPlan(a.plan, statusPlanned)
	download.RequestJSON = &requestJSON
	return a.service.db.Write(ctx, func(tx *store.Tx) (err error) {
		if a.downloadID, err = tx.CreateDownload(ctx, download); err != nil {
			return err
		}
		a.logPath = filepath.Join(logs, fmt.Sprintf("download_%d.log", a.downloadID))
		if err := tx.SetDownloadLogPath(ctx, a.downloadID, a.logPath); err != nil {
			return err
		}
		for _, link := range a.plan.SelectedLinks {
			item, err := tx.CreateDownloadItem(ctx, a.downloadID, link.ID)
			if err != nil {
				return err
			}
			a.items = append(a.items, item)
		}
		return nil
	})
}

// run downloads the links one after the other. However it ends, no link stays unfinished.
func (a *attempt) run(ctx context.Context, output func(chunk string)) (domain.DownloadExecutionResult, error) {
	// What happened is recorded even after ctx ended.
	recording := context.WithoutCancel(ctx)
	for i, link := range a.plan.SelectedLinks {
		if err := a.download(ctx, recording, i, link, output); err != nil {
			reason, interrupted := errors.AsType[interruption](err)
			if !interrupted {
				reason = stopped
			}
			message := reason.Error()
			interruptErr := a.interrupt(recording, a.items[i:], message)
			if interruptErr != nil || !interrupted && ctx.Err() == nil {
				return domain.DownloadExecutionResult{}, errors.Join(err, interruptErr)
			}
			return a.result(statusInterrupted, &message), nil
		}
	}
	status := statusCompleted
	if a.failed > 0 {
		status = statusFailed
	}
	summary := fmt.Sprintf("completed=%d failed=%d", a.completed, a.failed)
	if err := a.service.db.Write(recording, func(tx *store.Tx) error {
		return tx.UpdateDownloadStatus(recording, a.downloadID, status, a.exitCode, &summary)
	}); err != nil {
		return domain.DownloadExecutionResult{}, err
	}
	return a.result(status, nil), nil
}

// download fetches one link. An error means that the outcome is not recorded.
func (a *attempt) download(ctx, recording context.Context, index int, link domain.DownloadLink, output func(chunk string)) error {
	item := a.items[index]
	if err := a.service.db.Write(ctx, func(tx *store.Tx) error {
		if index == 0 {
			if err := tx.UpdateDownloadStatus(ctx, a.downloadID, statusRunning, nil, nil); err != nil {
				return err
			}
		}
		return tx.StartDownloadItem(ctx, item)
	}); err != nil {
		return err
	}

	result, err := a.service.newFetch(a.megaGet, link, a.plan.OutputDir, output).run(ctx)
	if err != nil {
		return err
	}
	a.exitCode = &result.ExitCode
	status := statusCompleted
	if result.ExitCode == 0 {
		a.completed++
	} else {
		status = statusFailed
		a.failed++
	}
	return a.service.db.Write(recording, func(tx *store.Tx) error {
		return tx.FinishDownloadItem(recording, item, status, &result.ExitCode, optional(mega.CombineOutput(result)))
	})
}

// interrupt marks the download and the given items as interrupted.
func (a *attempt) interrupt(ctx context.Context, items []int64, message string) error {
	return a.service.db.Write(ctx, func(tx *store.Tx) error {
		for _, item := range items {
			if err := tx.FinishDownloadItem(ctx, item, statusInterrupted, nil, &message); err != nil {
				return err
			}
		}
		return tx.UpdateDownloadStatus(ctx, a.downloadID, statusInterrupted, nil, &message)
	})
}

func (a *attempt) result(status string, message *string) domain.DownloadExecutionResult {
	return domain.DownloadExecutionResult{
		DownloadID: a.downloadID, RecordGroupID: a.plan.RecordGroupID, Status: status,
		Completed: a.completed, Failed: a.failed, OutputDir: a.plan.OutputDir, Message: message,
	}
}

func optional(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}

// DownloadActor downloads the undownloaded links of an actor's newest unfinished records, one
// record after the other. A record whose undownloaded links are all excluded by the file type
// filters is skipped and does not count. The batch stops after a record that was interrupted.
func (s *Service) DownloadActor(ctx context.Context, request ActorRequest, hooks Hooks) (domain.ActorDownloadResult, error) {
	records, skipped, err := s.selectRecords(ctx, request)
	if err != nil {
		return domain.ActorDownloadResult{}, err
	}
	result := domain.ActorDownloadResult{ActorID: request.ActorID, SelectedCount: int64(len(records))}
	switch {
	case len(records) > 0:
	case skipped:
		result.Message = new(fmt.Sprintf(
			"Nothing to download for actor id %d: the file type settings exclude every undownloaded link.", request.ActorID))
	default:
		result.Message = new(fmt.Sprintf("No undownloaded records found for actor id %d.", request.ActorID))
	}
	for _, id := range records {
		recordRequest := Request{Record: id, IncludePar2: request.IncludePar2, Types: request.Types, OnlyUndownloaded: true}
		if request.Output != "" {
			recordRequest.Output = filepath.Join(request.Output, id)
		}
		download, err := s.Download(ctx, recordRequest, hooks)
		if errors.Is(err, errNothingToDownload) {
			continue // Another download finished the record in the meantime.
		}
		if err != nil {
			return domain.ActorDownloadResult{}, err
		}
		result.Results = append(result.Results, download)
		if download.Status == statusInterrupted {
			result.Message = download.Message
			break
		}
	}
	return result, nil
}

// selectRecords returns the ids of the records for an actor batch, newest first. skipped reports
// whether it passed over a record because the filters exclude its undownloaded links.
func (s *Service) selectRecords(ctx context.Context, request ActorRequest) (ids []string, skipped bool, err error) {
	if err := s.db.RequireActor(ctx, request.ActorID); err != nil {
		return nil, false, err
	}
	count, err := store.NormalizeLimit(request.Count)
	if err != nil {
		return nil, false, err
	}
	settings, err := config.Load(s.configPath)
	if err != nil {
		return nil, false, err
	}
	filter := store.RecordFilter{ActorID: &request.ActorID, OnlyUndownloaded: true}
	for page := int64(1); ; page++ {
		records, err := s.db.ListRecords(ctx, filter, page, store.MaxLimit, store.DefaultRecordSort)
		if err != nil {
			return nil, false, err
		}
		for _, summary := range records.Items {
			id := strconv.FormatInt(summary.ID, 10)
			record, err := s.db.GetRecord(ctx, id)
			if err != nil {
				return nil, false, err
			}
			recordRequest := Request{IncludePar2: request.IncludePar2, Types: request.Types, OnlyUndownloaded: true}
			err = filterLinks(&domain.DownloadPlan{}, record, recordRequest, settings.IncludePar2ByDefault)
			if errors.Is(err, errNothingToDownload) {
				skipped = true
				continue
			}
			if err != nil {
				return nil, false, err
			}
			if ids = append(ids, id); int64(len(ids)) == count {
				return ids, skipped, nil
			}
		}
		if page >= records.TotalPages {
			return ids, skipped, nil
		}
	}
}
