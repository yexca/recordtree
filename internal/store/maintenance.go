package store

import (
	"context"
	"errors"
	"fmt"
	"os"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/yexca/recordtree/internal/domain"
)

// QuickCheck checks the structure of the database file. It returns "ok" or the first problem.
func (r Reader) QuickCheck(ctx context.Context) (string, error) {
	result, err := selectOne(ctx, r, column[string], `PRAGMA quick_check(1)`)
	if err != nil {
		return "", err
	}
	return *result, nil
}

// CountForeignKeyViolations counts the rows that refer to a missing row.
func (r Reader) CountForeignKeyViolations(ctx context.Context) (int64, error) {
	return r.selectCount(ctx, `SELECT COUNT(*) FROM pragma_foreign_key_check`)
}

// CountOrphans counts the rows that nothing refers to and those that refer to a missing row.
func (r Reader) CountOrphans(ctx context.Context) (domain.OrphanReport, error) {
	report, err := selectOne(ctx, r, func(o *domain.OrphanReport) []any {
		return []any{
			&o.ActorsWithoutRecords, &o.SourcesWithoutRecords, &o.RecordActorOrphans, &o.RecordSourceOrphans,
			&o.LinksWithoutRecord, &o.DownloadsWithoutRecord, &o.DownloadItemsWithoutDownload, &o.DownloadItemsWithoutLink,
		}
	}, `
		SELECT
			(SELECT COUNT(*) FROM actors a
				WHERE NOT EXISTS (SELECT 1 FROM record_group_actors rga WHERE rga.actor_id = a.id)),
			(SELECT COUNT(*) FROM sources s
				WHERE NOT EXISTS (SELECT 1 FROM record_group_sources rgs WHERE rgs.source_id = s.id)),
			(SELECT COUNT(*) FROM record_group_actors rga
				WHERE NOT EXISTS (SELECT 1 FROM record_groups rg WHERE rg.id = rga.record_group_id)
					OR NOT EXISTS (SELECT 1 FROM actors a WHERE a.id = rga.actor_id)),
			(SELECT COUNT(*) FROM record_group_sources rgs
				WHERE NOT EXISTS (SELECT 1 FROM record_groups rg WHERE rg.id = rgs.record_group_id)
					OR NOT EXISTS (SELECT 1 FROM sources s WHERE s.id = rgs.source_id)),
			(SELECT COUNT(*) FROM download_links dl
				WHERE NOT EXISTS (SELECT 1 FROM record_groups rg WHERE rg.id = dl.record_group_id)),
			(SELECT COUNT(*) FROM downloads d
				WHERE NOT EXISTS (SELECT 1 FROM record_groups rg WHERE rg.id = d.record_group_id)),
			(SELECT COUNT(*) FROM download_items di
				WHERE NOT EXISTS (SELECT 1 FROM downloads d WHERE d.id = di.download_id)),
			(SELECT COUNT(*) FROM download_items di
				WHERE NOT EXISTS (SELECT 1 FROM download_links dl WHERE dl.id = di.link_id))
	`)
	if err != nil {
		return domain.OrphanReport{}, err
	}
	counts := *report
	counts.OK = counts == domain.OrphanReport{}
	return counts, nil
}

// Analyze refreshes the statistics that SQLite plans queries with.
func (db *DB) Analyze(ctx context.Context) error {
	if err := db.Write(ctx, func(tx *Tx) error {
		_, err := tx.exec(ctx, `ANALYZE`)
		return err
	}); err != nil {
		return err
	}
	// A connection loads the statistics when it opens, so the idle ones make room for new ones.
	db.reader.SetMaxIdleConns(0)
	db.reader.SetMaxIdleConns(readConnections)
	return nil
}

// Vacuum rebuilds the database file without its unused space. While another process writes, it
// waits for a few seconds and then returns a DatabaseBusyError.
func (db *DB) Vacuum(ctx context.Context) error {
	if _, err := db.writer.ExecContext(ctx, `VACUUM`); err != nil {
		if failure, ok := errors.AsType[*sqlite.Error](err); ok && failure.Code()&0xff == sqlite3.SQLITE_BUSY {
			return &domain.DatabaseBusyError{Err: err}
		}
		return fmt.Errorf("vacuum database: %w", err)
	}
	// The result is in the write-ahead log. The file shrinks when the log is merged into it, which
	// waits for running queries and otherwise happens at a later checkpoint.
	if _, err := db.writer.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return fmt.Errorf("shrink database: %w", err)
	}
	return nil
}

// Backup copies the last committed state of the database to a new file at path, or over the file
// that is there. The file appears only when it is complete.
func (db *DB) Backup(ctx context.Context, path string) (err error) {
	partial := path + ".partial"
	defer func() {
		if err != nil {
			err = fmt.Errorf("back up database: %w", err)
			os.Remove(partial)
		}
	}()
	connection, err := db.reader.Conn(ctx)
	if err != nil {
		return err
	}
	defer connection.Close()
	err = connection.Raw(func(driver any) error {
		backup, err := driver.(interface {
			NewBackup(destination string) (*sqlite.Backup, error)
		}).NewBackup(fileURI(partial, nil))
		if err != nil {
			return err
		}
		// One step copies every page, so a write in between cannot start the copy over.
		_, err = backup.Step(-1)
		return errors.Join(err, backup.Finish())
	})
	if err != nil {
		return err
	}
	return os.Rename(partial, path)
}
