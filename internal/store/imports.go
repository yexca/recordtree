package store

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/yexca/recordtree/internal/domain"
)

// CreateImport records the start of an import and returns its id.
func (tx *Tx) CreateImport(ctx context.Context, sourcePath string, sourceSize int64) (int64, error) {
	return tx.insert(ctx, `
		INSERT INTO imports (source_path, source_file_name, source_file_size, started_at, status)
		VALUES (?, ?, ?, `+sqlNow+`, 'running')
	`, sourcePath, filepath.Base(sourcePath), sourceSize)
}

// FinishImport records the final status and counts of an import.
func (tx *Tx) FinishImport(ctx context.Context, importID int64, stats domain.ImportStats, status string, notes *string) error {
	_, err := tx.exec(ctx, `
		UPDATE imports
		SET finished_at = `+sqlNow+`,
			status = ?,
			total_rows = ?,
			inserted_groups = ?,
			updated_groups = ?,
			unchanged_groups = ?,
			removed_groups = ?,
			link_sets_changed = ?,
			inserted_links = ?,
			removed_links = ?,
			error_count = ?,
			notes = ?
		WHERE id = ?
	`, status, stats.TotalRows, stats.InsertedGroups, stats.UpdatedGroups, stats.UnchangedGroups, stats.RemovedGroups,
		stats.LinkSetsChanged, stats.InsertedLinks, stats.RemovedLinks, stats.ErrorCount, notes, importID)
	return err
}

// FailImport marks an import as failed with a message, without counts.
func (tx *Tx) FailImport(ctx context.Context, importID int64, message string) error {
	_, err := tx.exec(ctx, `
		UPDATE imports SET finished_at = `+sqlNow+`, status = 'failed', notes = ? WHERE id = ?
	`, message, importID)
	return err
}

// AddImportError records a row-level error of an import.
func (tx *Tx) AddImportError(ctx context.Context, importID int64, rowError *domain.ImportRowError) error {
	_, err := tx.exec(ctx, `
		INSERT INTO import_errors (import_id, row_number, source_key, error_type, message, raw_value, created_at)
		VALUES (?, ?, ?, ?, ?, ?, `+sqlNow+`)
	`, importID, rowError.RowNumber, rowError.SourceKey, rowError.ErrorType, rowError.Message, rowError.RawValue)
	return err
}

const selectImports = `
	SELECT id, source_path, source_file_name, source_file_size, started_at, finished_at, status,
		COALESCE(total_rows, 0), COALESCE(inserted_groups, 0), COALESCE(updated_groups, 0),
		COALESCE(unchanged_groups, 0), COALESCE(removed_groups, 0), COALESCE(link_sets_changed, 0),
		COALESCE(inserted_links, 0), COALESCE(removed_links, 0), COALESCE(error_count, 0), notes
	FROM imports
`

func scanImport(i *domain.ImportDetail) []any {
	return []any{
		&i.ID, &i.SourcePath, &i.SourceFileName, &i.SourceFileSize, &i.StartedAt, &i.FinishedAt, &i.Status,
		&i.TotalRows, &i.InsertedGroups, &i.UpdatedGroups, &i.UnchangedGroups, &i.RemovedGroups, &i.LinkSetsChanged,
		&i.InsertedLinks, &i.RemovedLinks, &i.ErrorCount, &i.Notes,
	}
}

// CountImports counts the imports with a status, or all of them for an empty status.
func (r Reader) CountImports(ctx context.Context, status string) (int64, error) {
	return r.selectCount(ctx, `SELECT COUNT(*) FROM imports WHERE ? IN ('', status)`, status)
}

// ListImports returns imports from new to old, with a status or, for an empty status, all of them.
func (r Reader) ListImports(ctx context.Context, status string, limit, offset int64) ([]domain.ImportDetail, error) {
	return selectAll(ctx, r, scanImport, selectImports+`
		WHERE ? IN ('', status)
		ORDER BY id DESC
		LIMIT ? OFFSET ?
	`, status, limit, offset)
}

// GetImport returns one import, or a NotFoundError.
func (r Reader) GetImport(ctx context.Context, importID int64) (*domain.ImportDetail, error) {
	detail, err := selectOne(ctx, r, scanImport, selectImports+`WHERE id = ?`, importID)
	if err == nil && detail == nil {
		err = &domain.NotFoundError{Message: fmt.Sprintf("Import not found: %d", importID)}
	}
	return detail, err
}

// CountImportErrors counts the row-level errors of an import.
func (r Reader) CountImportErrors(ctx context.Context, importID int64) (int64, error) {
	return r.selectCount(ctx, `SELECT COUNT(*) FROM import_errors WHERE import_id = ?`, importID)
}

// ListImportErrors returns the row-level errors of an import in the order they were found. A
// negative limit returns all of them.
func (r Reader) ListImportErrors(ctx context.Context, importID, limit, offset int64) ([]domain.ImportErrorSummary, error) {
	return selectAll(ctx, r, func(e *domain.ImportErrorSummary) []any {
		return []any{&e.ID, &e.ImportID, &e.RowNumber, &e.SourceKey, &e.ErrorType, &e.Message, &e.RawValue, &e.CreatedAt}
	}, `
		SELECT id, import_id, row_number, source_key, error_type, message, raw_value, created_at
		FROM import_errors
		WHERE import_id = ?
		ORDER BY id
		LIMIT ? OFFSET ?
	`, importID, limit, offset)
}
