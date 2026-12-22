package store

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/yexca/recordtree/internal/domain"
)

func TestDamagedLibraryIsReported(t *testing.T) {
	db := openEmpty(t, filepath.Join(t.TempDir(), "library.sqlite3"))
	write(t, db, func(tx *Tx) {
		groupID, linkIDs := addRecord(t, tx, testRecord("Actor", "Title", "Platform", nil, "a"))
		addCompletedDownload(t, tx, groupID, linkIDs[0])
	})
	// Every kind of damage has another count, so that no two of them can be mixed up.
	execute(t, db, `
		PRAGMA foreign_keys = OFF;
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1)
			INSERT INTO actors(name, name_normalized) SELECT 'unused ' || i, 'unused ' || i FROM n;
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2)
			INSERT INTO sources(name, name_normalized) SELECT 'unused ' || i, 'unused ' || i FROM n;
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 3)
			INSERT INTO record_group_actors(record_group_id, actor_id) SELECT 1, 900 + i FROM n;
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 4)
			INSERT INTO record_group_sources(record_group_id, source_id) SELECT 1, 900 + i FROM n;
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 6)
			INSERT INTO downloads(record_group_id, requested_at, output_dir, selected_bytes, status)
			SELECT 900 + i, '', '', 0, 'completed' FROM n;
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 7)
			INSERT INTO download_items(download_id, link_id, status) SELECT 900 + i, 1, 'completed' FROM n;
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 8)
			INSERT INTO download_items(download_id, link_id, status) SELECT 1, 900 + i, 'completed' FROM n;
		PRAGMA foreign_keys = ON;
	`)
	orphans, err := db.CountOrphans(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "orphans", orphans, domain.OrphanReport{
		ActorsWithoutRecords: 1, SourcesWithoutRecords: 2, RecordActorOrphans: 3, RecordSourceOrphans: 4,
		DownloadsWithoutRecord: 6, DownloadItemsWithoutDownload: 7, DownloadItemsWithoutLink: 8,
	})
	violations, err := db.CountForeignKeyViolations(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "foreign key violations", violations, int64(3+4+6+7+8))
}

func TestVacuumExplainsAnotherWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "library.sqlite3")
	db, other := openEmpty(t, path), open(t, path) // SQLite treats them like two processes.
	execute(t, db, `PRAGMA busy_timeout = 0`)
	write(t, other, func(*Tx) {
		wantError[*domain.DatabaseBusyError](t, db.Vacuum(t.Context()), "Another RecordTree process")
	})
	if err := db.Vacuum(t.Context()); err != nil {
		t.Error(err)
	}
}

func TestHugePageIsBehindEveryRow(t *testing.T) {
	for _, page := range []int64{math.MaxInt64 / 50, math.MaxInt64} {
		limit, offset, err := NormalizePage(page, 50)
		if err != nil || limit != 50 || offset < math.MaxInt64/2 {
			t.Errorf("page %d: got limit %d, offset %d, error %v", page, limit, offset, err)
		}
	}
}
