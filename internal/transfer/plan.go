package transfer

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
)

const par2 = ".par2"

// Plan selects the links of a request and works out where they go and the space they need. A
// request that selects nothing is a ValidationError.
func (s *Service) Plan(ctx context.Context, request Request) (*domain.DownloadPlan, error) {
	settings, err := config.Load(s.configPath)
	if err != nil {
		return nil, err
	}
	return s.plan(ctx, settings, request)
}

func (s *Service) plan(ctx context.Context, settings config.Config, request Request) (*domain.DownloadPlan, error) {
	record, err := s.db.GetRecord(ctx, request.Record)
	if err != nil {
		return nil, err
	}
	plan := &domain.DownloadPlan{RecordGroupID: record.ID, Actor: record.Actor, Title: record.Title}
	if request.LinkIDs != nil {
		err = chooseLinks(plan, record, request)
	} else {
		err = filterLinks(plan, record, request, settings.IncludePar2ByDefault)
	}
	if err != nil {
		return nil, err
	}
	for _, link := range plan.SelectedLinks {
		plan.SelectedBytes += link.SizeBytes
	}
	plan.MarginBytes = domain.CalculateMargin(plan.SelectedBytes, settings.SafetyMarginPercent, settings.SafetyMarginMinMB)
	plan.RequiredBytes = domain.CalculateRequiredBytes(plan.SelectedBytes, settings.SafetyMarginPercent, settings.SafetyMarginMinMB)

	if plan.OutputDir, err = outputFolder(settings, record, request.Output); err != nil {
		return nil, err
	}
	folder, err := nearestFolder(plan.OutputDir)
	if err != nil {
		return nil, err
	}
	free, err := s.disk.FreeBytes(folder)
	if err != nil {
		return nil, err
	}
	plan.FreeBytesBefore = &free
	return plan, nil
}

// chooseLinks selects the links that the request lists, in the order of the record.
func chooseLinks(plan *domain.DownloadPlan, record *domain.RecordDetail, request Request) error {
	var unknown []string
	for _, id := range sortedIDs(request.LinkIDs) {
		if !slices.ContainsFunc(record.Links, func(link domain.LinkSummary) bool { return link.ID == id }) {
			unknown = append(unknown, fmt.Sprint(id))
		}
	}
	if len(unknown) > 0 {
		return &domain.ValidationError{
			Message: fmt.Sprintf("Not active links of record %d: %s", record.ID, strings.Join(unknown, ", ")),
		}
	}
	if len(request.LinkIDs) == 0 {
		return &domain.ValidationError{Message: "No links selected."}
	}
	plan.SelectedLinks = selectLinks(record, request.OnlyUndownloaded, func(link domain.LinkSummary) bool {
		return slices.Contains(request.LinkIDs, link.ID)
	})
	if len(plan.SelectedLinks) == 0 {
		return &domain.ValidationError{Message: "No links selected: every selected link is already downloaded."}
	}
	plan.IncludePar2 = slices.ContainsFunc(plan.SelectedLinks, func(link domain.DownloadLink) bool { return hasType(link.FileType, par2) })
	return nil
}

// errNothingToDownload is the cause when no link of a record passes the filters of a request.
var errNothingToDownload = errors.New("nothing to download")

// filterLinks selects links by file type. The error for no match wraps errNothingToDownload.
func filterLinks(plan *domain.DownloadPlan, record *domain.RecordDetail, request Request, par2ByDefault bool) error {
	plan.IncludePar2 = request.IncludePar2 || par2ByDefault
	if request.Types != nil {
		plan.TypeFilter = domain.ParseTypeFilter(*request.Types)
	}
	plan.SelectedLinks = selectLinks(record, request.OnlyUndownloaded, func(link domain.LinkSummary) bool {
		return (plan.IncludePar2 || !hasType(link.FileType, par2)) &&
			(plan.TypeFilter == nil || link.FileType != nil && slices.Contains(plan.TypeFilter, *link.FileType))
	})
	if len(plan.SelectedLinks) > 0 {
		return nil
	}
	filters := "excluding .par2"
	if plan.IncludePar2 {
		filters = "including .par2"
	}
	if plan.TypeFilter != nil {
		filters += " and applying --types " + strings.Join(plan.TypeFilter, ",")
	}
	return &domain.ValidationError{Message: "No links selected after " + filters + ".", Err: errNothingToDownload}
}

func selectLinks(record *domain.RecordDetail, onlyUndownloaded bool, selected func(domain.LinkSummary) bool) []domain.DownloadLink {
	var links []domain.DownloadLink
	for _, link := range record.Links {
		if selected(link) && !(onlyUndownloaded && link.Status == statusCompleted) {
			links = append(links, domain.DownloadLink{
				ID: link.ID, LinkOrder: link.LinkOrder, MegaURL: link.MegaURL, FileName: link.FileName,
				FileType: link.FileType, SizeBytes: link.SizeBytes, FormattedSize: link.FormattedSize,
			})
		}
	}
	return links
}

func hasType(fileType *string, want string) bool { return fileType != nil && *fileType == want }

// sortedIDs returns the ids in order without repeats. The result is never nil.
func sortedIDs(ids []int64) []int64 {
	sorted := append([]int64{}, ids...)
	slices.Sort(sorted)
	return slices.Compact(sorted)
}

// outputFolder returns the absolute folder of a download. output is the folder of the request, or
// empty for the folder template.
func outputFolder(settings config.Config, record *domain.RecordDetail, output string) (string, error) {
	if output != "" {
		return config.AbsolutePath(output)
	}
	folder, err := domain.RenderDownloadFolderTemplate(settings.FolderTemplate, domain.DownloadTemplateContext{
		RecordGroupID: record.ID, Actor: record.Actor, Title: record.Title, Source: record.Source,
		SourceKey: record.SourceKey, DeliveryDate: record.DeliveryDate, EntryDate: record.EntryDate,
	})
	if err != nil {
		return "", err
	}
	return config.AbsolutePath(filepath.Join(settings.DownloadsDir, folder))
}
