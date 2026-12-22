package transfer

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/store"
)

// formatRequest returns the request_json of a download, which resumes it later. The text is the
// same as the one Python writes: sorted keys with spaces after the separators.
func formatRequest(request Request, outputDir string) (string, error) {
	linkIDs := optionalList(request.LinkIDs)
	if linkIDs != nil {
		*linkIDs = sortedIDs(*linkIDs)
	}
	data, err := json.Marshal(struct {
		IncludePar2      bool     `json:"include_par2"`
		Kind             string   `json:"kind"`
		LinkIDs          *[]int64 `json:"link_ids"`
		OnlyUndownloaded bool     `json:"only_undownloaded"`
		Output           string   `json:"output"`
		Record           string   `json:"record_id_or_key"`
		Types            *string  `json:"types"`
	}{
		IncludePar2: request.IncludePar2, Kind: "record", OnlyUndownloaded: request.OnlyUndownloaded,
		Output: outputDir, Record: request.Record, Types: request.Types,
		LinkIDs: linkIDs,
	}, jsontext.SpaceAfterColon(true), jsontext.SpaceAfterComma(true))
	if err != nil {
		return "", fmt.Errorf("format download request: %w", err)
	}
	return string(data), nil
}

// ResumeRequest returns the request that finishes a recorded download. A download without a usable
// request is a ValidationError.
func (s *Service) ResumeRequest(ctx context.Context, downloadID int64) (Request, error) {
	download, err := s.getDownload(ctx, downloadID)
	if err != nil {
		return Request{}, err
	}
	invalid := func(problem string) (Request, error) {
		return Request{}, &domain.ValidationError{Message: fmt.Sprintf("Download %d %s", downloadID, problem)}
	}
	if download.RequestJSON == nil || *download.RequestJSON == "" {
		return invalid("does not have resumable request metadata.")
	}
	var payload any
	if err := json.Unmarshal([]byte(*download.RequestJSON), &payload, jsontext.AllowDuplicateNames(true)); err != nil {
		return invalid("has invalid request metadata.")
	}
	fields, ok := payload.(map[string]any)
	if !ok || fields["kind"] != "record" {
		return invalid("cannot be resumed from this request type.")
	}
	var request Request
	if request.Record, ok = fields["record_id_or_key"].(string); !ok || domain.Strip(request.Record) == "" {
		return invalid("has invalid resume target.")
	}
	if links := fields["link_ids"]; links != nil {
		if request.LinkIDs, ok = linkIDs(links); !ok {
			return invalid("has invalid selected links.")
		}
	}
	request.IncludePar2 = fields["include_par2"] == true
	if types, ok := fields["types"].(string); ok {
		request.Types = &types
	}
	if output, ok := fields["output"].(string); ok && domain.Strip(output) != "" {
		request.Output = output
	}
	onlyUndownloaded, recorded := fields["only_undownloaded"]
	// Resuming chosen links finishes the ones that are not downloaded yet, even when the original
	// request downloaded completed links again on purpose.
	request.OnlyUndownloaded = !recorded || onlyUndownloaded == true || request.LinkIDs != nil
	return request, nil
}

// linkIDs converts a decoded JSON list of whole numbers.
func linkIDs(value any) ([]int64, bool) {
	list, ok := value.([]any)
	if !ok {
		return nil, false
	}
	ids := make([]int64, len(list))
	for i, item := range list {
		number, ok := item.(float64)
		if ids[i] = int64(number); !ok || float64(ids[i]) != number {
			return nil, false
		}
	}
	return ids, true
}

// Log returns everything that MEGAcmd wrote during a download. A download without a log file is a
// NotFoundError.
func (s *Service) Log(ctx context.Context, downloadID int64) (string, error) {
	download, err := s.getDownload(ctx, downloadID)
	if err != nil {
		return "", err
	}
	if download.LogPath == nil || *download.LogPath == "" {
		return "", &domain.NotFoundError{Message: fmt.Sprintf("Download log not found: %d", downloadID)}
	}
	settings, err := config.Load(s.configPath)
	if err != nil {
		return "", err
	}
	logs, err := config.AbsolutePath(settings.LogsDir)
	if err != nil {
		return "", err
	}
	path, err := config.AbsolutePath(*download.LogPath)
	if err != nil {
		return "", err
	}
	if relative, err := filepath.Rel(logs, path); err != nil || !filepath.IsLocal(relative) {
		return "", &domain.ValidationError{Message: fmt.Sprintf("Download %d has an invalid log path.", downloadID)}
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return "", &domain.NotFoundError{Message: fmt.Sprintf("Download log file is missing: %d", downloadID)}
	}
	text, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read download log: %w", err)
	}
	return strings.ToValidUTF8(string(text), "\ufffd"), nil
}

func (s *Service) getDownload(ctx context.Context, downloadID int64) (*domain.DownloadDetail, error) {
	if downloadID < 1 {
		return nil, &domain.ValidationError{Message: "Download id must be at least 1."}
	}
	return s.db.GetDownload(ctx, downloadID)
}

// MarkInterrupted marks the downloads that an earlier process left unfinished and returns their
// number. Call it once at startup, before any download runs.
func (s *Service) MarkInterrupted(ctx context.Context) (int64, error) {
	var changed int64
	err := s.db.Write(ctx, func(tx *store.Tx) (err error) {
		changed, err = tx.MarkInterruptedDownloads(ctx, recovered)
		return err
	})
	return changed, err
}

// outputLog appends the output of a download to a file, which it creates with the first text, and
// forwards it.
type outputLog struct {
	path    string
	forward func(chunk string) // May be nil.
	file    *os.File
	failed  bool
}

func (l *outputLog) write(chunk string) {
	if !l.failed {
		if err := l.append(chunk); err != nil {
			// The download goes on, and the live output tells why its log is incomplete.
			l.failed = true
			chunk = "Could not write the download log: " + err.Error() + "\n" + chunk
		}
	}
	if l.forward != nil {
		l.forward(chunk)
	}
}

func (l *outputLog) append(chunk string) (err error) {
	if l.file == nil {
		if l.file, err = os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666); err != nil {
			return err
		}
	}
	_, err = l.file.WriteString(chunk)
	return err
}

func (l *outputLog) close() {
	if l.file != nil {
		l.file.Close()
	}
}
