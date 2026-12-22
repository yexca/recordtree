package store

import (
	"context"
	"fmt"

	"github.com/yexca/recordtree/internal/domain"
)

// NewDownload is a download attempt to record.
type NewDownload struct {
	RecordGroupID   int64
	OutputDir       string
	SelectedBytes   int64
	FreeBytesBefore *int64
	Status          string
	Message         *string
	RequestJSON     *string // The request to repeat when the user resumes the download.
	LogPath         *string
}

// NewDownloadFromPlan returns the attempt to carry out a plan, with the given status.
func NewDownloadFromPlan(plan *domain.DownloadPlan, status string) NewDownload {
	return NewDownload{
		RecordGroupID:   plan.RecordGroupID,
		OutputDir:       plan.OutputDir,
		SelectedBytes:   plan.SelectedBytes,
		FreeBytesBefore: plan.FreeBytesBefore,
		Status:          status,
	}
}

// CreateDownload records a download attempt and returns its id.
func (tx *Tx) CreateDownload(ctx context.Context, download NewDownload) (int64, error) {
	return tx.insert(ctx, `
		INSERT INTO downloads (
			record_group_id, requested_at, output_dir, selected_bytes, free_bytes_before, status, message, request_json, log_path
		)
		VALUES (?, `+sqlNow+`, ?, ?, ?, ?, ?, ?, ?)
	`, download.RecordGroupID, download.OutputDir, download.SelectedBytes, download.FreeBytesBefore, download.Status,
		download.Message, download.RequestJSON, download.LogPath)
}

// SetDownloadLogPath records where the output of a download is logged. The path contains the id
// of the download, so it is known only after CreateDownload.
func (tx *Tx) SetDownloadLogPath(ctx context.Context, downloadID int64, logPath string) error {
	_, err := tx.exec(ctx, `UPDATE downloads SET log_path = ? WHERE id = ?`, logPath, downloadID)
	return err
}

// UpdateDownloadStatus overwrites the status, exit code, and message of a download.
func (tx *Tx) UpdateDownloadStatus(ctx context.Context, downloadID int64, status string, exitCode *int64, message *string) error {
	_, err := tx.exec(ctx, `
		UPDATE downloads SET status = ?, mega_exit_code = ?, message = ? WHERE id = ?
	`, status, exitCode, message, downloadID)
	return err
}

// CreateDownloadItem adds a planned link to a download and returns the id of the item.
func (tx *Tx) CreateDownloadItem(ctx context.Context, downloadID, linkID int64) (int64, error) {
	return tx.insert(ctx, `
		INSERT INTO download_items (download_id, link_id, status) VALUES (?, ?, 'planned')
	`, downloadID, linkID)
}

// StartDownloadItem marks an item as running.
func (tx *Tx) StartDownloadItem(ctx context.Context, itemID int64) error {
	_, err := tx.exec(ctx, `UPDATE download_items SET status = 'running', started_at = `+sqlNow+` WHERE id = ?`, itemID)
	return err
}

// FinishDownloadItem records the final status of an item.
func (tx *Tx) FinishDownloadItem(ctx context.Context, itemID int64, status string, exitCode *int64, message *string) error {
	_, err := tx.exec(ctx, `
		UPDATE download_items SET status = ?, finished_at = `+sqlNow+`, mega_exit_code = ?, message = ? WHERE id = ?
	`, status, exitCode, message, itemID)
	return err
}

// MarkInterruptedDownloads marks the unfinished downloads and items an earlier process left behind
// as interrupted, appends message to each, and returns the number of downloads.
func (tx *Tx) MarkInterruptedDownloads(ctx context.Context, message string) (int64, error) {
	const appendMessage = `CASE WHEN message IS NULL OR message = '' THEN ? ELSE message || char(10) || ? END`
	result, err := tx.exec(ctx, `
		UPDATE downloads
		SET status = 'interrupted', message = `+appendMessage+`
		WHERE status IN ('planned', 'queued', 'running')
	`, message, message)
	if err != nil {
		return 0, err
	}
	if _, err := tx.exec(ctx, `
		UPDATE download_items
		SET status = 'interrupted', finished_at = `+sqlNow+`, message = `+appendMessage+`
		WHERE status IN ('planned', 'queued', 'running')
			AND EXISTS (SELECT 1 FROM downloads d WHERE d.id = download_items.download_id AND d.status = 'interrupted')
	`, message, message); err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// DownloadFilter selects downloads. Zero values do not filter.
type DownloadFilter struct {
	Status   string
	RecordID *int64
}

func (f DownloadFilter) where() conditions {
	var where conditions
	if f.Status != "" {
		where.add(`d.status = ?`, f.Status)
	}
	if f.RecordID != nil {
		where.add(`d.record_group_id = ?`, *f.RecordID)
	}
	return where
}

const selectDownloads = `
	SELECT d.id, d.record_group_id, rg.title, rg.actor_raw, rg.source_name, d.requested_at, d.output_dir,
		d.selected_bytes, d.free_bytes_before, d.status, d.mega_exit_code, d.message, d.request_json, d.log_path,
		COUNT(di.id),
		COUNT(CASE WHEN di.status = 'completed' THEN 1 END),
		COUNT(CASE WHEN di.status = 'failed' THEN 1 END)
	FROM downloads d
	JOIN record_groups rg ON rg.id = d.record_group_id
	LEFT JOIN download_items di ON di.download_id = d.id
`

func scanDownload(d *domain.DownloadDetail) []any {
	return []any{
		&d.ID, &d.RecordGroupID, &d.RecordTitle, &d.Actor, &d.Source, &d.RequestedAt, &d.OutputDir, &d.SelectedBytes,
		&d.FreeBytesBefore, &d.Status, &d.MegaExitCode, &d.Message, &d.RequestJSON, &d.LogPath,
		&d.ItemCount, &d.CompletedCount, &d.FailedCount,
	}
}

// CountDownloads counts the downloads that match a filter.
func (r Reader) CountDownloads(ctx context.Context, filter DownloadFilter) (int64, error) {
	where := filter.where()
	return r.selectCount(ctx, `SELECT COUNT(*) FROM downloads d `+where.sql(), where.arguments...)
}

// ListDownloads returns the downloads that match a filter from new to old.
func (r Reader) ListDownloads(ctx context.Context, filter DownloadFilter, limit, offset int64) ([]domain.DownloadDetail, error) {
	where := filter.where()
	return selectAll(ctx, r, scanDownload, selectDownloads+where.sql()+`
		GROUP BY d.id
		ORDER BY d.id DESC
		LIMIT ? OFFSET ?
	`, append(where.arguments, limit, offset)...)
}

// GetDownload returns one download, or a NotFoundError.
func (r Reader) GetDownload(ctx context.Context, downloadID int64) (*domain.DownloadDetail, error) {
	detail, err := selectOne(ctx, r, scanDownload, selectDownloads+`WHERE d.id = ? GROUP BY d.id`, downloadID)
	if err == nil && detail == nil {
		err = &domain.NotFoundError{Message: fmt.Sprintf("Download not found: %d", downloadID)}
	}
	return detail, err
}

// ListDownloadItems returns the items of a download in link order.
func (r Reader) ListDownloadItems(ctx context.Context, downloadID int64) ([]domain.DownloadItemDetail, error) {
	return selectAll(ctx, r, func(i *domain.DownloadItemDetail) []any {
		return []any{
			&i.ID, &i.DownloadID, &i.LinkID, &i.LinkOrder, &i.MegaURL, &i.FileName, &i.FileType, &i.SizeBytes,
			&i.FormattedSize, &i.Status, &i.StartedAt, &i.FinishedAt, &i.MegaExitCode, &i.Message,
		}
	}, `
		SELECT di.id, di.download_id, di.link_id, dl.link_order, dl.mega_url, dl.file_name, dl.file_type, dl.size_bytes,
			dl.formatted_size, di.status, di.started_at, di.finished_at, di.mega_exit_code, di.message
		FROM download_items di
		JOIN download_links dl ON dl.id = di.link_id
		WHERE di.download_id = ?
		ORDER BY dl.link_order, di.id
	`, downloadID)
}
