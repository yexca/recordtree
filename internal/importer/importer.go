// Package importer makes the library database mirror a Record Tree workbook. The rules are in
// docs/maintainer-guide/data-contract.md.
package importer

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/store"
	"github.com/yexca/recordtree/internal/workbook"
)

// Extensions lists the file name extensions that Import accepts.
var Extensions = []string{".xlsx", ".xlsm"}

// largeRemovalPercent is the share of the library's records that an import removes at most unless
// the user allows more. A workbook that is cut off or filtered would otherwise empty the library.
const largeRemovalPercent = 10

// Options control an import.
type Options struct {
	// AllowLargeRemoval lets the import remove any number of records. Without it, an import that
	// would remove more than largeRemovalPercent of them fails with a domain.LargeRemovalError.
	AllowLargeRemoval bool
	// Progress may be nil. It is called on the same goroutine, in the "Writing" phase inside the
	// write transaction, so it must be quick and must not write to the database.
	Progress func(domain.ImportProgress)
}

// Import reads the workbook at path as the complete library and makes the database match it. The
// database must have its schema, and logs go to the directory of the configuration.
//
// A file that does not exist or has another extension is refused without a trace. Any later error
// marks the import as failed, and the library stays as it was. Row-level errors do not fail an
// import: they are stored with it and written to a CSV file in the log directory.
//
// The whole workbook is read before the one transaction that writes, so other writers wait only
// for the writes.
func Import(
	ctx context.Context, db *store.DB, settings config.Config, path string, options Options,
) (*domain.ImportResult, error) {
	path, size, err := checkSource(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(settings.LogsDir, 0o777); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}
	result := &domain.ImportResult{SourcePath: path}
	err = db.Write(ctx, func(tx *store.Tx) (err error) {
		result.ImportID, err = tx.CreateImport(ctx, path, size)
		return err
	})
	if err != nil {
		return nil, err
	}
	reporter := &progressReporter{report: options.Progress, sourcePath: path}
	if err := run(ctx, db, settings.LogsDir, result, reporter, options.AllowLargeRemoval); err != nil {
		// Also when the caller canceled the import.
		ctx := context.WithoutCancel(ctx)
		markFailed := func(tx *store.Tx) error { return tx.FailImport(ctx, result.ImportID, err.Error()) }
		if failure := db.Write(ctx, markFailed); failure != nil {
			return nil, errors.Join(err, failure)
		}
		return nil, err
	}
	return result, nil
}

// CheckSource returns the error with which Import refuses a file that does not exist or has another
// extension, so that a caller can ask before it prepares the database.
func CheckSource(path string) error {
	_, _, err := checkSource(path)
	return err
}

// checkSource returns the absolute path and the size of a file to import.
func checkSource(path string) (string, int64, error) {
	path, err := config.ResolvePath(".", path)
	if err != nil {
		return "", 0, err
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", 0, &domain.NotFoundError{Message: "Import source does not exist: " + path}
	}
	if err != nil {
		return "", 0, fmt.Errorf("check import source: %w", err)
	}
	if extension := domain.CaseFold(filepath.Ext(path)); !slices.Contains(Extensions, extension) {
		return "", 0, &domain.ValidationError{Message: "Unsupported import file extension: " + extension}
	}
	return path, info.Size(), nil
}

// run does the work of an import that has its database row, and completes result.
func run(
	ctx context.Context, db *store.DB, logsDir string, result *domain.ImportResult, reporter *progressReporter, allowLargeRemoval bool,
) error {
	rows, err := readWorkbook(ctx, result.SourcePath, reporter)
	if err != nil {
		return err
	}
	if len(rows.records) == 0 {
		return &domain.ValidationError{Message: "Workbook has no valid rows, so the library was left unchanged."}
	}
	library := newLibrary(rows.records)
	rowErrors := append(rows.errors, library.repeats...)
	result.ExtraColumns = rows.extraColumns
	result.Notes = notes(rows.extraColumns, library)
	result.Status = "completed"
	if len(rowErrors) > 0 {
		result.Status = "completed_with_errors"
	}
	result.Stats = domain.ImportStats{TotalRows: rows.count, ErrorCount: int64(len(rowErrors))}

	total := rows.count + int64(len(library.entries))
	err = db.Write(ctx, func(tx *store.Tx) error {
		for _, rowError := range rowErrors {
			if err := tx.AddImportError(ctx, result.ImportID, rowError); err != nil {
				return err
			}
		}
		err := syncLibrary(ctx, tx, library, allowLargeRemoval, &result.Stats, func(written int64) {
			reporter.update("Writing", rows.count+written, total)
		})
		if err != nil {
			return err
		}
		return tx.FinishImport(ctx, result.ImportID, result.Stats, result.Status, result.Notes)
	})
	if err != nil || len(rowErrors) == 0 {
		return err
	}
	result.ErrorCSVPath, err = writeErrorCSV(ctx, db, result.ImportID, logsDir)
	return err
}

// workbookRows is the content of a workbook. Empty rows do not count.
type workbookRows struct {
	records      []*domain.ImportRecord
	errors       []*domain.ImportRowError
	count        int64
	extraColumns []string
}

func readWorkbook(ctx context.Context, path string, reporter *progressReporter) (*workbookRows, error) {
	sheet, err := workbook.Open(path)
	if err != nil {
		return nil, unreadable(err)
	}
	defer sheet.Close()
	total := max(sheet.LastRow()-1, 0)
	reporter.update("Importing", 0, total)

	rows := &workbookRows{}
	var mapping columns
	hasHeader := false
	for row, err := range sheet.Rows() {
		if err != nil {
			return nil, unreadable(err)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !hasHeader {
			hasHeader = true
			header := row
			if row.Number > 1 {
				header.Cells = nil // The first row is empty.
			}
			if mapping, rows.extraColumns, err = mapHeader(header.Cells); err != nil {
				return nil, err
			}
			continue
		}
		if isEmpty(row.Cells) {
			continue
		}
		rows.count++
		record, rowError := parseRow(row, mapping)
		if rowError != nil {
			rows.errors = append(rows.errors, rowError)
		} else {
			rows.records = append(rows.records, record)
		}
		reporter.update("Reading", rows.count, total)
	}
	if !hasHeader {
		return nil, &domain.ValidationError{Message: "Workbook has no header row."}
	}
	return rows, nil
}

// unreadable reports a damaged file, or one of another format, to the user.
func unreadable(err error) error {
	return &domain.ValidationError{Message: "Workbook cannot be read: " + err.Error(), Err: err}
}

func notes(extraColumns []string, l *library) *string {
	var parts []string
	if len(extraColumns) > 0 {
		parts = append(parts, "Extra Excel columns ignored: "+strings.Join(extraColumns, ", "))
	}
	if l.mergedRows > 0 {
		parts = append(parts, fmt.Sprintf("Duplicate Excel records merged: %d source keys, %d extra rows", l.mergedKeys, l.mergedRows))
	}
	if parts == nil {
		return nil
	}
	return new(strings.Join(parts, "; "))
}

// writeErrorCSV writes the row-level errors of an import and returns the path of the file.
func writeErrorCSV(ctx context.Context, db *store.DB, importID int64, logsDir string) (*string, error) {
	rowErrors, err := db.ListImportErrors(ctx, importID, -1, 0)
	if err != nil {
		return nil, err
	}
	optional := func(text *string) string {
		if text == nil {
			return ""
		}
		return *text
	}
	records := [][]string{{"import_id", "row_number", "source_key", "error_type", "message", "raw_value", "created_at"}}
	for _, e := range rowErrors {
		number := ""
		if e.RowNumber != nil {
			number = strconv.FormatInt(*e.RowNumber, 10)
		}
		records = append(records, []string{
			strconv.FormatInt(e.ImportID, 10), number, optional(e.SourceKey), e.ErrorType, e.Message, optional(e.RawValue), e.CreatedAt,
		})
	}
	path := filepath.Join(logsDir, fmt.Sprintf("import_%d_errors.csv", importID))
	file, err := os.Create(path)
	if err != nil {
		return nil, fmt.Errorf("write import errors: %w", err)
	}
	if err := errors.Join(csv.NewWriter(file).WriteAll(records), file.Close()); err != nil {
		return nil, fmt.Errorf("write import errors: %w", err)
	}
	return &path, nil
}

// progressSteps is the number of progress reports per phase. Each one becomes an event of a WebUI
// job.
const progressSteps = 200

// progressReporter forwards about progressSteps reports per phase, and the last row of each.
type progressReporter struct {
	report     func(domain.ImportProgress) // May be nil.
	sourcePath string
	phase      string
	reported   int64
}

// update reports a step of a phase. total is an estimate while the workbook is read, because a
// sheet can hold more rows than it declares.
func (r *progressReporter) update(phase string, completed, total int64) {
	if r.report == nil {
		return
	}
	atEnd := completed == total
	total = max(total, completed)
	step := max(1, total/progressSteps)
	if phase == r.phase && !atEnd && completed-r.reported < step {
		return
	}
	r.phase, r.reported = phase, completed
	r.report(domain.ImportProgress{SourcePath: r.sourcePath, CompletedRows: completed, TotalRows: new(total), Phase: phase})
}
