package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yexca/recordtree/internal/domain"
)

// testRecord returns a record with one link per name.
func testRecord(actor, title, source string, deliveryDate *string, links ...string) *domain.ImportRecord {
	record := &domain.ImportRecord{ActorRaw: actor, Title: title, SourceName: source, DeliveryDate: deliveryDate}
	for i, link := range links {
		record.Links = append(record.Links, domain.LinkItem{
			LinkOrder: int64(i + 1), MegaURL: "https://example.invalid/" + link, FileType: new(".mp4"), SizeBytes: 100,
		})
	}
	return record
}

// addRecord stores a record the way an import does and returns its id with those of its links.
func addRecord(t testing.TB, tx *Tx, record *domain.ImportRecord) (groupID int64, linkIDs []int64) {
	t.Helper()
	const now = "2026-01-02T03:04:05.678Z"
	groupID, err := tx.InsertGroup(t.Context(), record, domain.BuildSourceKey(record), now)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(
		tx.ReplaceActorMapping(t.Context(), groupID, record.ActorRaw),
		tx.ReplaceSourceMapping(t.Context(), groupID, record.SourceName),
	); err != nil {
		t.Fatal(err)
	}
	for i := range record.Links {
		id, err := tx.InsertLink(t.Context(), groupID, &record.Links[i], now)
		if err != nil {
			t.Fatal(err)
		}
		linkIDs = append(linkIDs, id)
	}
	return groupID, linkIDs
}

func addCompletedDownload(t testing.TB, tx *Tx, groupID, linkID int64) {
	t.Helper()
	downloadID, err := tx.CreateDownload(t.Context(), NewDownload{RecordGroupID: groupID, Status: "completed"})
	if err != nil {
		t.Fatal(err)
	}
	itemID, err := tx.CreateDownloadItem(t.Context(), downloadID, linkID)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(
		tx.StartDownloadItem(t.Context(), itemID),
		tx.FinishDownloadItem(t.Context(), itemID, "completed", new(int64(0)), nil),
	); err != nil {
		t.Fatal(err)
	}
}

// write runs change in a transaction that must succeed.
func write(t testing.TB, db *DB, change func(tx *Tx)) {
	t.Helper()
	if err := db.Write(t.Context(), func(tx *Tx) error { change(tx); return nil }); err != nil {
		t.Fatal(err)
	}
}

// execute runs statements that no method offers, such as the tables of an old release.
func execute(t testing.TB, db *DB, statements string) {
	t.Helper()
	if _, err := db.writer.ExecContext(t.Context(), statements); err != nil {
		t.Fatal(err)
	}
}

// wantError fails unless err is of type E and its message contains text.
func wantError[E error](t testing.TB, err error, text string) {
	t.Helper()
	if _, ok := errors.AsType[E](err); !ok || !strings.Contains(err.Error(), text) {
		t.Errorf("got error %T %v, want %T containing %q", err, err, *new(E), text)
	}
}

func titles(records []domain.RecordSummary) []string {
	result := make([]string, len(records))
	for i, record := range records {
		result[i] = record.Title
	}
	return result
}

func equal(t testing.TB, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

func TestInitializeSchemaKeepsExistingData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "library.sqlite3")
	db := openEmpty(t, path)
	write(t, db, func(tx *Tx) {
		groupID, links := addRecord(t, tx, testRecord("Actor A", "Title", "Source", nil, "a"))
		addCompletedDownload(t, tx, groupID, links[0])
		if err := tx.SetActorFavorite(t.Context(), 1, true); err != nil {
			t.Fatal(err)
		}
		importID, err := tx.CreateImport(t.Context(), "library.xlsx", 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.AddImportError(t.Context(), importID, &domain.ImportRowError{ErrorType: "date_invalid", Message: "Synthetic"}); err != nil {
			t.Fatal(err)
		}
	})
	before := dumpTables(t, db)
	for _, table := range before {
		if len(table) == 1 { // Only its name.
			t.Errorf("%v is empty, so the test says nothing about it", table[0])
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db = openEmpty(t, path)
	version, err := db.StoredSchemaVersion(t.Context())
	if err != nil || version != "3" {
		t.Errorf("schema version %q, %v", version, err)
	}
	for i, table := range dumpTables(t, db) {
		if table[0] != "schema_meta" { // Holds the time of the last initialization.
			equal(t, fmt.Sprint(table[0]), table, before[i])
		}
	}
}

func TestUnsupportedSchemaIsRejected(t *testing.T) {
	const meta = `CREATE TABLE schema_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at TEXT NOT NULL);`
	const groups = `CREATE TABLE record_groups (id INTEGER PRIMARY KEY, source_type TEXT NOT NULL);`
	const actors = `CREATE TABLE actors (id INTEGER PRIMARY KEY, name TEXT); INSERT INTO actors VALUES (1, 'Synthetic Actor');`
	version := func(value string) string {
		return `INSERT INTO schema_meta VALUES ('schema_version', '` + value + `', '2026-01-01');`
	}
	for name, test := range map[string]struct{ tables, message string }{
		"older":                     {meta + version("2") + groups, "uses schema version 2, which this release cannot upgrade"},
		"unknown":                   {groups, "uses schema version unknown"},
		"not a number":              {meta + version("x") + groups, "uses schema version unknown"},
		"newer":                     {meta + version("4") + groups, "newer than supported version 3"},
		"newer without its records": {meta + version("4"), "newer than supported version 3"},
	} {
		t.Run(name, func(t *testing.T) {
			db := open(t, filepath.Join(t.TempDir(), "library.sqlite3"))
			execute(t, db, test.tables+actors)
			before := dumpTables(t, db)
			wantError[*domain.ConfigError](t, db.RequireSupportedSchema(t.Context()), test.message)
			wantError[*domain.ConfigError](t, db.InitializeSchema(t.Context()), test.message)
			equal(t, "tables", dumpTables(t, db), before)
		})
	}
}

func TestDatabasePathsWithSpecialCharacters(t *testing.T) {
	for _, name := range []string{"with space", "100% #1 & a=b;c", "图书馆 été", "%41+", "a'b"} {
		t.Run(name, func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), name)
			if err := os.Mkdir(directory, 0o755); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(directory, name+".sqlite3")
			db := openEmpty(t, path)
			equal(t, "path", db.Path(), path)
			if _, err := db.Stats(t.Context()); err != nil {
				t.Fatal(err)
			}
			entries, err := os.ReadDir(directory)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries { // The database and its write-ahead log.
				if !strings.HasPrefix(entry.Name(), name+".sqlite3") {
					t.Errorf("unexpected file %q", entry.Name())
				}
			}
			if _, err := os.Stat(path); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestOpenReportsMissingDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "library.sqlite3")
	if db, err := Open(t.Context(), path); err == nil {
		db.Close()
		t.Error("got no error")
	}
}

func TestEveryConnectionHasItsSettings(t *testing.T) {
	db := openEmpty(t, filepath.Join(t.TempDir(), "library.sqlite3"))
	check := func(t *testing.T, query func(pragma string, value *string) error, queryOnly string) {
		for pragma, want := range map[string]string{
			"foreign_keys": "1", "journal_mode": "wal", "synchronous": "1", "busy_timeout": "5000", "query_only": queryOnly,
		} {
			var got string
			if err := query(pragma, &got); err != nil || got != want {
				t.Errorf("%s is %q, %v, want %q", pragma, got, err, want)
			}
		}
	}
	for i := range readConnections { // Each stays in use, so the pool opens the next one.
		connection, err := db.reader.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer connection.Close()
		t.Run(fmt.Sprintf("reader %d", i), func(t *testing.T) {
			check(t, func(pragma string, value *string) error {
				return connection.QueryRowContext(t.Context(), "PRAGMA "+pragma).Scan(value)
			}, "1")
			if _, err := connection.ExecContext(t.Context(), "DELETE FROM actors"); err == nil {
				t.Error("a read connection wrote to the database")
			}
		})
	}
	t.Run("writer", func(t *testing.T) {
		check(t, func(pragma string, value *string) error {
			return db.writer.QueryRowContext(t.Context(), "PRAGMA "+pragma).Scan(value)
		}, "0")
	})
}

func TestWriteIsAtomicAndIsolated(t *testing.T) {
	db := openEmpty(t, filepath.Join(t.TempDir(), "library.sqlite3"))
	count := func(r Reader) int {
		t.Helper()
		groups, err := r.ListGroups(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return len(groups)
	}
	failure := errors.New("synthetic failure")
	err := db.Write(t.Context(), func(tx *Tx) error {
		addRecord(t, tx, testRecord("Actor A", "Title", "Source", nil, "a"))
		equal(t, "groups in the transaction", count(tx.Reader), 1)
		equal(t, "groups outside the transaction", count(db.Reader), 0)
		return failure
	})
	equal(t, "error", err, failure)
	equal(t, "groups after a rollback", count(db.Reader), 0)

	func() {
		defer func() { recover() }()
		db.Write(t.Context(), func(tx *Tx) error {
			addRecord(t, tx, testRecord("Actor A", "Title", "Source", nil, "a"))
			panic("synthetic panic")
		})
	}()
	equal(t, "groups after a panic", count(db.Reader), 0)

	canceled, cancel := context.WithCancel(t.Context())
	err = db.Write(canceled, func(tx *Tx) error {
		addRecord(t, tx, testRecord("Actor A", "Title", "Source", nil, "a"))
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got error %v, want a cancellation", err)
	}
	equal(t, "groups after a cancellation", count(db.Reader), 0)

	write(t, db, func(tx *Tx) { addRecord(t, tx, testRecord("Actor A", "Title", "Source", nil, "a")) })
	equal(t, "groups after a commit", count(db.Reader), 1)
}

// database/sql rolls back in the background when the context ends. What comes after that fails with
// an error of its own, which must not hide the cancellation from the caller.
func TestWriteReportsACancellationAfterItsRollback(t *testing.T) {
	db := openEmpty(t, filepath.Join(t.TempDir(), "library.sqlite3"))
	for _, step := range []string{"statement", "commit"} {
		t.Run(step, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var failure error
			err := db.Write(ctx, func(tx *Tx) error {
				cancel()
				for failure == nil { // Until the rollback is done.
					_, failure = tx.exec(context.WithoutCancel(ctx), `DELETE FROM actors`)
				}
				if step == "commit" {
					return nil
				}
				return failure
			})
			if !errors.Is(err, context.Canceled) {
				t.Errorf("got error %v, want a cancellation", err)
			}
			if step == "statement" && !errors.Is(err, failure) {
				t.Errorf("got error %v, want it to keep %v", err, failure)
			}
		})
	}
}

func TestConcurrentWritesAndReads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "library.sqlite3")
	// Two handles on one file behave like the server and a command that run at the same time.
	databases := []*DB{openEmpty(t, path), openEmpty(t, path)}
	const workers, writes = 4, 10
	var group sync.WaitGroup
	for worker := range workers {
		db := databases[worker%len(databases)]
		group.Go(func() {
			for i := range writes {
				err := db.Write(t.Context(), func(tx *Tx) error {
					// Reading first would fail with SQLITE_BUSY in a transaction that is not immediate.
					if _, err := tx.ListActiveGroupIDs(t.Context()); err != nil {
						return err
					}
					record := testRecord("Actor", fmt.Sprintf("Title %d %d", worker, i), "Source", nil)
					_, err := tx.InsertGroup(t.Context(), record, domain.BuildSourceKey(record), "")
					return err
				})
				if err != nil {
					t.Error(err)
				}
			}
		})
		group.Go(func() {
			for range writes {
				if _, err := db.Stats(t.Context()); err != nil {
					t.Error(err)
				}
			}
		})
	}
	group.Wait()
	stats, err := databases[0].Stats(t.Context())
	if err != nil || stats.TotalRecordGroups != workers*writes {
		t.Errorf("got %d records, %v, want %d", stats.TotalRecordGroups, err, workers*writes)
	}
}

// The server records downloads while a command imports in another process, for longer than SQLite
// itself waits.
func TestWriteWaitsForAnotherProcess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "library.sqlite3")
	db, other := openEmpty(t, path), openEmpty(t, path)
	if _, err := db.writer.ExecContext(t.Context(), "PRAGMA busy_timeout = 1"); err != nil {
		t.Fatal(err)
	}
	nothing := func(*Tx) error { return nil }
	written := make(chan error, 1)
	err := other.Write(t.Context(), func(*Tx) error {
		canceled, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		if err := db.Write(canceled, nothing); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("got error %v, want the end of the context", err)
		}
		go func() { written <- db.Write(t.Context(), nothing) }()
		select {
		case err := <-written:
			t.Errorf("the write ended during another one: %v", err)
			written <- err
		case <-time.After(200 * time.Millisecond):
		}
		return nil
	})
	if err := errors.Join(err, <-written); err != nil {
		t.Error(err)
	}
}

func TestStoredMetadataEqualsItsRecord(t *testing.T) {
	db := openEmpty(t, filepath.Join(t.TempDir(), "library.sqlite3"))
	full := testRecord("Actor A", "Title", "Source", new("2026-01-02"), "a", "b")
	full.EntryDate, full.Note, full.DuplicateSearchRaw = new("2026-01-03"), new("note"), new("search")
	full.UploadTitle, full.SizeRaw, full.SizeBytes = "upload", new("1 GB"), new(int64(1_000_000_000))
	full.Links[0].FileName, full.Links[0].FormattedSize = new("a.mp4"), new("100 B")
	full.Links[1].FileType = nil
	records := []*domain.ImportRecord{full, testRecord("", "", "", nil)}
	write(t, db, func(tx *Tx) {
		for _, record := range records {
			addRecord(t, tx, record)
		}
	})

	groups, err := db.ListGroups(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for i, record := range records {
		want := NewGroupMetadata(record, domain.BuildSourceKey(record))
		if groups[i].GroupMetadata != want {
			t.Errorf("got %+v, want %+v", groups[i].GroupMetadata, want)
		}
	}
	links, err := db.ListLinks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "links", len(links), 2)
	for i, link := range links {
		if link.LinkMetadata != NewLinkMetadata(&full.Links[i]) || link.MegaURL != full.Links[i].MegaURL || link.RecordGroupID != groups[0].ID {
			t.Errorf("got link %+v, want %+v", link, full.Links[i])
		}
	}
}

func TestTimesAreStoredInUTCWithMilliseconds(t *testing.T) {
	db := openEmpty(t, filepath.Join(t.TempDir(), "library.sqlite3"))
	write(t, db, func(tx *Tx) {
		groupID, linkIDs := addRecord(t, tx, testRecord("Actor A", "Title", "Source", nil, "a"))
		addCompletedDownload(t, tx, groupID, linkIDs[0])
		if _, err := tx.CreateImport(t.Context(), "library.xlsx", 1); err != nil {
			t.Fatal(err)
		}
	})
	download, err := db.GetDownload(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	items, err := db.ListDownloadItems(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := db.GetImport(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	format := regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$`)
	for _, value := range []string{download.RequestedAt, *items[0].StartedAt, *items[0].FinishedAt, attempt.StartedAt} {
		if !format.MatchString(value) {
			t.Errorf("unexpected time %q", value)
		}
	}
}

func TestMissingRowsAreNotFound(t *testing.T) {
	db := openEmpty(t, filepath.Join(t.TempDir(), "library.sqlite3"))
	_, err := db.GetImport(t.Context(), 9)
	wantError[*domain.NotFoundError](t, err, "Import not found: 9")
	_, err = db.GetDownload(t.Context(), 9)
	wantError[*domain.NotFoundError](t, err, "Download not found: 9")
	_, err = db.GetRecord(t.Context(), "99999999999999999999")
	wantError[*domain.NotFoundError](t, err, "Record not found: 99999999999999999999")
	_, err = db.GetRecord(t.Context(), "")
	wantError[*domain.NotFoundError](t, err, "Record not found: ")
}

func TestSearchAndStats(t *testing.T) {
	db := openEmpty(t, filepath.Join(t.TempDir(), "library.sqlite3"))
	var sleep int64
	write(t, db, func(tx *Tx) {
		if _, err := tx.CreateImport(t.Context(), "fixture.xlsx", 16); err != nil {
			t.Fatal(err)
		}
		groupID, links := addRecord(t, tx, testRecord("Actor A", "ASMR sleep", "niconico", new("2026-01-02"), "a/1", "a/2"))
		addCompletedDownload(t, tx, groupID, links[0])
		sleep = groupID
		groupID, links = addRecord(t, tx, testRecord("Actor B", "music hour", "Withny", new("2026-02-02"), "b/1"))
		addCompletedDownload(t, tx, groupID, links[0])
		talk := testRecord("Actor C", "Talk", "rPlay", nil, "c/1")
		talk.UploadTitle = "ASMR upload title"
		addRecord(t, tx, talk)
	})
	ctx := t.Context()
	// records returns the titles that a query finds.
	records := func(result []domain.RecordSummary, err error) []string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return titles(result)
	}

	actors, err := db.SearchActors(ctx, "actor", DefaultLimit)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "actors", actors, []domain.ActorSummary{
		{ID: actors[0].ID, Name: "Actor A", RecordCount: 1, UndownloadedCount: 1},
		{ID: actors[1].ID, Name: "Actor B", RecordCount: 1},
		{ID: actors[2].ID, Name: "Actor C", RecordCount: 1, UndownloadedCount: 1},
	})
	actorA, actorB := actors[0].ID, actors[1].ID
	equal(t, "title", records(db.SearchTitle(ctx, "asmr", DefaultLimit)), []string{"ASMR sleep", "Talk"})
	equal(t, "source", records(db.SearchSource(ctx, "WITH", DefaultLimit)), []string{"music hour"})
	equal(t, "date", records(db.SearchDate(ctx, "2026-01-01", "2026-01-31", DefaultLimit)), []string{"ASMR sleep"})
	equal(t, "undownloaded", records(db.ListUndownloaded(ctx, "", "", nil, DefaultLimit)), []string{"ASMR sleep", "Talk"})
	equal(t, "undownloaded of source", records(db.ListUndownloaded(ctx, "", "rplay", nil, DefaultLimit)), []string{"Talk"})
	equal(t, "undownloaded of A", records(db.ListUndownloaded(ctx, "", "", &actorA, DefaultLimit)), []string{"ASMR sleep"})
	equal(t, "undownloaded of B", records(db.ListUndownloaded(ctx, "", "", &actorB, DefaultLimit)), []string{})
	equal(t, "records of A", records(db.ListActorRecords(ctx, actorA, DefaultLimit)), []string{"ASMR sleep"})

	detail, err := db.GetRecord(ctx, fmt.Sprint(sleep))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "download label", detail.Downloaded, domain.DownloadedPartial)
	equal(t, "link statuses", []string{detail.Links[0].Status, detail.Links[1].Status}, []string{"completed", "none"})
	byKey, err := db.GetRecord(ctx, detail.SourceKey)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "record by source key", byKey, detail)

	stats, err := db.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "recent imports", len(stats.RecentImports), 1)
	equal(t, "recent downloads", len(stats.RecentDownloads), 2)
	stats.RecentImports, stats.RecentDownloads = nil, nil
	equal(t, "stats", stats, domain.StatsResult{
		TotalRecordGroups: 3, ActiveLinkCount: 4, ActorCount: 3, SourceCount: 3,
		DownloadedAll: 1, DownloadedPartial: 1, DownloadedNone: 1,
	})

	_, err = db.SearchActors(ctx, "actor", 0)
	wantError[*domain.ValidationError](t, err, "Limit must be at least 1.")
	_, err = db.ListActorRecords(ctx, 999999, DefaultLimit)
	wantError[*domain.NotFoundError](t, err, "Actor not found: 999999")
	_, err = db.SearchDate(ctx, "", "", DefaultLimit)
	wantError[*domain.ValidationError](t, err, "search-date requires --from or --to.")
}
