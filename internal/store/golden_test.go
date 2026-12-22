package store

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/golden"
)

// goldenStore is what the Python code reads from the fixture library.
type goldenStore struct {
	Tables []jsontext.Value `json:"tables"`
	Calls  []goldenCall     `json:"calls"`
}

type goldenCall struct {
	Call           string         `json:"call"`
	Args           jsontext.Value `json:"args"`
	golden.Outcome `json:",embed"`
}

// arguments holds the arguments of every recorded call, by their Python names.
type arguments struct {
	RecordID       *int64  `json:"record_id"`
	RecordIDOrKey  string  `json:"record_id_or_key"`
	Title          string  `json:"title"`
	Keyword        string  `json:"keyword"`
	Name           string  `json:"name"`
	Actor          string  `json:"actor"`
	ActorID        *int64  `json:"actor_id"`
	ActorIDs       []int64 `json:"actor_ids"`
	Source         string  `json:"source"`
	SourceID       int64   `json:"source_id"`
	SourceIDs      []int64 `json:"source_ids"`
	DateFrom       string  `json:"date_from"`
	DateTo         string  `json:"date_to"`
	Downloaded     string  `json:"downloaded"`
	FileType       string  `json:"file_type"`
	OnlyUndown     bool    `json:"only_undownloaded"`
	FavoritesOnly  bool    `json:"favorites_only"`
	FavoritesFirst bool    `json:"favorites_first"`
	Sort           *string `json:"sort"`
	Page           int64   `json:"page"`
	PageSize       int64   `json:"page_size"`
	Limit          int64   `json:"limit"`
	Offset         int64   `json:"offset"`
	Status         string  `json:"status"`
	ImportID       int64   `json:"import_id"`
	DownloadID     int64   `json:"download_id"`
}

// call runs the Go counterpart of a recorded Python call.
func (c goldenCall) call(ctx context.Context, r Reader) (any, error) {
	args := arguments{Page: 1, PageSize: DefaultLimit, Limit: DefaultLimit}
	if err := json.Unmarshal(c.Args, &args, json.RejectUnknownMembers(true)); err != nil {
		return nil, err
	}
	sort := func(byDefault string) string {
		if args.Sort != nil {
			return *args.Sort
		}
		return byDefault
	}
	records := RecordFilter{
		RecordID: args.RecordID, Title: args.Title, Actor: args.Actor, ActorID: args.ActorID, Source: args.Source,
		DateFrom: args.DateFrom, DateTo: args.DateTo, Downloaded: args.Downloaded, FileType: args.FileType, OnlyUndownloaded: args.OnlyUndown,
	}
	downloads := DownloadFilter{Status: args.Status, RecordID: args.RecordID}
	switch c.Call {
	case "stats":
		return r.Stats(ctx)
	case "list_records":
		return r.ListRecords(ctx, records, args.Page, args.PageSize, sort(DefaultRecordSort))
	case "record_status_counts":
		return r.CountRecordsByStatus(ctx, records)
	case "list_actor_page":
		return r.ListActors(ctx, ActorQuery{
			Name: args.Name, Sort: sort(DefaultActorSort), FavoritesOnly: args.FavoritesOnly, FavoritesFirst: args.FavoritesFirst,
		}, args.Page, args.PageSize)
	case "list_platform_page":
		return r.ListPlatforms(ctx, args.Name, args.Page, args.PageSize)
	case "search_actor":
		return r.SearchActors(ctx, args.Name, args.Limit)
	case "search_platform":
		return r.SearchPlatforms(ctx, args.Name, args.Limit)
	case "search_title":
		return r.SearchTitle(ctx, args.Keyword, args.Limit)
	case "search_source":
		return r.SearchSource(ctx, args.Source, args.Limit)
	case "search_date":
		return r.SearchDate(ctx, args.DateFrom, args.DateTo, args.Limit)
	case "get_actor":
		return r.GetActor(ctx, *args.ActorID)
	case "list_actor_records":
		return r.ListActorRecords(ctx, *args.ActorID, args.Limit)
	case "get_platform":
		return r.GetPlatform(ctx, args.SourceID)
	case "list_platform_records":
		return r.ListPlatformRecords(ctx, args.SourceID, args.Limit)
	case "actor_undownloaded_counts":
		return r.CountActorUndownloaded(ctx, args.ActorIDs)
	case "platform_undownloaded_counts":
		return r.CountPlatformUndownloaded(ctx, args.SourceIDs)
	case "list_undownloaded":
		return r.ListUndownloaded(ctx, args.Actor, args.Source, args.ActorID, args.Limit)
	case "get_info":
		return r.GetRecord(ctx, args.RecordIDOrKey)
	case "count_imports":
		return r.CountImports(ctx, args.Status)
	case "list_imports":
		return r.ListImports(ctx, args.Status, args.Limit, args.Offset)
	case "get_import":
		return missingAsNull(r.GetImport(ctx, args.ImportID))
	case "count_errors":
		return r.CountImportErrors(ctx, args.ImportID)
	case "list_error_details":
		return r.ListImportErrors(ctx, args.ImportID, args.Limit, args.Offset)
	case "count_downloads":
		return r.CountDownloads(ctx, downloads)
	case "list_downloads":
		return r.ListDownloads(ctx, downloads, args.Limit, args.Offset)
	case "get_download":
		return missingAsNull(r.GetDownload(ctx, args.DownloadID))
	case "list_download_items":
		return r.ListDownloadItems(ctx, args.DownloadID)
	}
	return nil, fmt.Errorf("no Go counterpart of %s", c.Call)
}

// missingAsNull turns a NotFoundError into null. The Python repositories return None for a
// missing import or download, and the application layer raises the error.
func missingAsNull[T any](value *T, err error) (*T, error) {
	if _, ok := err.(*domain.NotFoundError); ok {
		return nil, nil
	}
	return value, err
}

// operation is one step of the fixture library, which scripts/go_golden.py replays as well.
type operation struct {
	Op              string              `json:"op"`
	ID              int64               `json:"id"`
	IDs             []int64             `json:"ids"`
	LinkID          int64               `json:"link_id"`
	Row             int64               `json:"row"`
	Now             string              `json:"now"`
	Record          domain.ImportRecord `json:"record"`
	Link            domain.LinkItem     `json:"link"`
	SourcePath      string              `json:"source_path"`
	Size            int64               `json:"size"`
	Stats           domain.ImportStats  `json:"stats"`
	Status          string              `json:"status"`
	Notes           *string             `json:"notes"`
	Message         *string             `json:"message"`
	ExitCode        *int64              `json:"exit_code"`
	Favorite        bool                `json:"favorite"`
	OutputDir       string              `json:"output_dir"`
	SelectedBytes   int64               `json:"selected_bytes"`
	FreeBytesBefore *int64              `json:"free_bytes_before"`
	RequestJSON     *string             `json:"request_json"`
	LogPath         *string             `json:"log_path"`
	Error           struct {
		RowNumber *int64  `json:"row_number"`
		SourceKey *string `json:"source_key"`
		ErrorType string  `json:"error_type"`
		Message   string  `json:"message"`
		RawValue  *string `json:"raw_value"`
	} `json:"error"`
}

func (o *operation) apply(ctx context.Context, tx *Tx) error {
	mapNames := func(groupID int64) error {
		if err := tx.ReplaceActorMapping(ctx, groupID, o.Record.ActorRaw); err != nil {
			return err
		}
		return tx.ReplaceSourceMapping(ctx, groupID, o.Record.SourceName)
	}
	switch o.Op {
	case "create_import":
		_, err := tx.CreateImport(ctx, o.SourcePath, o.Size)
		return err
	case "finish_import":
		return tx.FinishImport(ctx, o.ID, o.Stats, o.Status, o.Notes)
	case "fail_import":
		return tx.FailImport(ctx, o.ID, *o.Message)
	case "add_import_error":
		return tx.AddImportError(ctx, o.ID, &domain.ImportRowError{
			ErrorType: o.Error.ErrorType, Message: o.Error.Message, RowNumber: o.Error.RowNumber,
			SourceKey: o.Error.SourceKey, RawValue: o.Error.RawValue,
		})
	case "insert_record":
		groupID, err := tx.InsertGroup(ctx, &o.Record, domain.BuildSourceKey(&o.Record), o.Now)
		if err != nil {
			return err
		}
		if err := mapNames(groupID); err != nil {
			return err
		}
		for i := range o.Record.Links {
			if _, err := tx.InsertLink(ctx, groupID, &o.Record.Links[i], o.Now); err != nil {
				return err
			}
		}
		return nil
	case "update_record":
		if err := tx.UpdateGroup(ctx, o.ID, &o.Record, domain.BuildSourceKey(&o.Record), o.Now); err != nil {
			return err
		}
		return mapNames(o.ID)
	case "touch_group":
		return tx.TouchGroup(ctx, o.ID, &o.Row, o.Now)
	case "remove_groups":
		if err := tx.MarkGroupsDeleted(ctx, o.IDs, o.Now); err != nil {
			return err
		}
		if err := tx.RemoveActorMappings(ctx, o.IDs); err != nil {
			return err
		}
		return tx.RemoveSourceMappings(ctx, o.IDs)
	case "insert_link":
		_, err := tx.InsertLink(ctx, o.ID, &o.Link, o.Now)
		return err
	case "update_link":
		return tx.UpdateLink(ctx, o.LinkID, o.ID, &o.Link, o.Now)
	case "touch_links":
		return tx.TouchLinks(ctx, o.IDs, o.Now)
	case "remove_links":
		return tx.MarkLinksDeleted(ctx, o.IDs, o.Now)
	case "prune":
		if err := tx.PruneUnusedActors(ctx); err != nil {
			return err
		}
		return tx.PruneUnusedSources(ctx)
	case "set_favorite":
		return tx.SetActorFavorite(ctx, o.ID, o.Favorite)
	case "add_download":
		download := NewDownloadFromPlan(&domain.DownloadPlan{
			RecordGroupID: o.ID, OutputDir: o.OutputDir, SelectedBytes: o.SelectedBytes, FreeBytesBefore: o.FreeBytesBefore,
		}, o.Status)
		download.Message, download.RequestJSON = o.Message, o.RequestJSON
		downloadID, err := tx.CreateDownload(ctx, download)
		if err != nil {
			return err
		}
		if o.LogPath != nil {
			if err := tx.SetDownloadLogPath(ctx, downloadID, *o.LogPath); err != nil {
				return err
			}
		}
		for _, linkID := range o.IDs {
			if _, err := tx.CreateDownloadItem(ctx, downloadID, linkID); err != nil {
				return err
			}
		}
		return nil
	case "update_download":
		return tx.UpdateDownloadStatus(ctx, o.ID, o.Status, o.ExitCode, o.Message)
	case "start_item":
		return tx.StartDownloadItem(ctx, o.ID)
	case "finish_item":
		return tx.FinishDownloadItem(ctx, o.ID, o.Status, o.ExitCode, o.Message)
	case "mark_interrupted":
		_, err := tx.MarkInterruptedDownloads(ctx, *o.Message)
		return err
	}
	return fmt.Errorf("unknown operation %q", o.Op)
}

// openEmpty creates a database with the current schema.
func openEmpty(t testing.TB, path string) *DB {
	t.Helper()
	db := open(t, path)
	if err := db.InitializeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	return db
}

func open(t testing.TB, path string) *DB {
	t.Helper()
	db, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

// openLibrary creates a database that holds the fixture library.
func openLibrary(t testing.TB, path string) *DB {
	t.Helper()
	library := golden.Load[struct {
		Operations []operation `json:"operations"`
		FixedTimes []string    `json:"fixed_times"`
	}](t, "library.json")
	db := openEmpty(t, path)
	err := db.Write(t.Context(), func(tx *Tx) error {
		for i := range library.Operations {
			if err := library.Operations[i].apply(t.Context(), tx); err != nil {
				return fmt.Errorf("operation %d, %s: %w", i, library.Operations[i].Op, err)
			}
		}
		for _, statement := range library.FixedTimes {
			if _, err := tx.exec(t.Context(), statement); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// dumpTables returns the schema and every row in the form of the golden file.
func dumpTables(t testing.TB, db *DB) [][]any {
	t.Helper()
	dump := func(name, query string) []any {
		rows, err := db.source.QueryContext(t.Context(), query)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		columns, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		table := []any{name}
		for rows.Next() {
			row, targets := make([]any, len(columns)), make([]any, len(columns))
			for i := range row {
				targets[i] = &row[i]
			}
			if err := rows.Scan(targets...); err != nil {
				t.Fatal(err)
			}
			table = append(table, row)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return table
	}
	tables := [][]any{dump("sqlite_master", "SELECT type, name, sql FROM sqlite_master ORDER BY type, name")}
	names, err := selectAll(t.Context(), db.Reader, column[string], "SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		tables = append(tables, dump(name, "SELECT * FROM "+name+" ORDER BY 1, 2"))
	}
	return tables
}

// checkLibrary compares the rows of a database and the result of every query with Python's.
func checkLibrary(t *testing.T, db *DB) {
	want := golden.Load[goldenStore](t, "store.json")
	tables := dumpTables(t, db)
	if len(tables) != len(want.Tables) {
		t.Fatalf("got %d tables, want %d", len(tables), len(want.Tables))
	}
	for i, table := range tables {
		t.Run(fmt.Sprint(table[0]), func(t *testing.T) {
			golden.Outcome{Result: want.Tables[i]}.Check(t, table, nil)
		})
	}
	for _, call := range want.Calls {
		name := string(call.Args)
		t.Run(call.Call+name[:min(len(name), 100)], func(t *testing.T) {
			result, err := call.call(t.Context(), db.Reader)
			call.Check(t, result, err)
		})
	}
}

func TestStoreMatchesPython(t *testing.T) {
	checkLibrary(t, openLibrary(t, filepath.Join(t.TempDir(), "library.sqlite3")))
}

// TestDatabaseFilesWorkInBothImplementations opens a database that Python wrote, and has Python
// open one that Go wrote. `make go-parity` sets the variable to a Python command.
func TestDatabaseFilesWorkInBothImplementations(t *testing.T) {
	python := strings.Fields(os.Getenv("RECORDTREE_PYTHON"))
	if len(python) == 0 {
		t.Skip("RECORDTREE_PYTHON is not set")
	}
	run := func(t *testing.T, command, path string) {
		t.Helper()
		script := filepath.Join("..", "..", "scripts", "go_golden.py")
		output, err := exec.CommandContext(t.Context(), python[0], append(python[1:], script, command, path)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", command, err, output)
		}
	}
	t.Run("written by Python", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "python.sqlite3")
		run(t, "build-db", path)
		db := open(t, path)
		if err := db.RequireSupportedSchema(t.Context()); err != nil {
			t.Fatal(err)
		}
		checkLibrary(t, db)
		before := dumpTables(t, db)
		if err := db.InitializeSchema(t.Context()); err != nil {
			t.Fatal(err)
		}
		if after := dumpTables(t, db); fmt.Sprint(before[0]) != fmt.Sprint(after[0]) {
			t.Error("InitializeSchema changed the schema that Python created")
		}
	})
	t.Run("written by Go", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "go.sqlite3")
		db := openLibrary(t, path)
		run(t, "verify-db", path) // While Go has the database open.
		checkLibrary(t, db)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		run(t, "verify-db", path)
		checkLibrary(t, open(t, path))
	})
}
