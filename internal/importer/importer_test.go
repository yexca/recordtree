package importer

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/store"
	"github.com/yexca/recordtree/internal/workbook/workbooktest"
)

var headers = []any{
	"Stream_Cv", "Stream_Date", "Stream_title", "Stream_EnterDate", "Stream_Remark", "Stream_Alltitle", "Stream_CVSign", "Stream_Planform",
	"Stream_MEGALinks", "Stream_telegram_Link", "Stream_MovieSize", "Stream_m4aSize",
}

// row returns a valid row of the export. The changes are headers without "Stream_" and values.
func row(title string, megaJSON string, changes ...any) []any {
	cells := []any{
		"Actor", "2026-01-02", title, "2026-01-03", nil, "Upload", "46024 - Actor", "Source", megaJSON, `{"telegram": []}`, "1.5 GB", "512 MB",
	}
	for i := 0; i < len(changes); i += 2 {
		for column, header := range headers {
			if header == "Stream_"+changes[i].(string) {
				cells[column] = changes[i+1]
			}
		}
	}
	return cells
}

// links returns MEGA JSON for files such as "a.mp4", which have the URL https://example.invalid/a.
func links(names ...string) string {
	items := make([]string, len(names))
	for i, name := range names {
		stem, _, _ := strings.Cut(name, ".")
		items[i] = fmt.Sprintf(`{"MEGALinks": "https://example.invalid/%s", "Size": 1024, "FileNames": "[Actor]%s"}`, stem, name)
	}
	return `{"MEGALinks": [` + strings.Join(items, ", ") + `]}`
}

// fixture is an empty library that imports workbooks.
type fixture struct {
	*testing.T
	db        *store.DB
	directory string
	settings  config.Config
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	directory := t.TempDir()
	return fixture{
		t, openDatabase(t, filepath.Join(directory, "library.sqlite3")), directory, config.Config{LogsDir: filepath.Join(directory, "logs", "imports")},
	}
}

func (f fixture) path() string { return filepath.Join(f.directory, "export.xlsx") }

// importRows imports a workbook with the headers of the export and these rows.
func (f fixture) importRows(rows ...[]any) *domain.ImportResult {
	f.Helper()
	workbooktest.WriteRows(f, f.path(), append([][]any{headers}, rows...)...)
	result, err := Import(f.Context(), f.db, f.settings, f.path(), Options{AllowLargeRemoval: true})
	if err != nil {
		f.Fatal(err)
	}
	return result
}

// checkStats compares the counts of an import. want leaves out those that are zero.
func (f fixture) checkStats(result *domain.ImportResult, want domain.ImportStats) {
	f.Helper()
	if result.Stats != want {
		f.Errorf("stats: got  %+v\n       want %+v", result.Stats, want)
	}
}

func (f fixture) record(id string) *domain.RecordDetail {
	f.Helper()
	record, err := f.db.GetRecord(f.Context(), id)
	if err != nil {
		f.Fatal(err)
	}
	return record
}

// linkIDs returns the ids of the active links of a record by file name.
func (f fixture) linkIDs(id string) map[string]int64 {
	f.Helper()
	ids := map[string]int64{}
	for _, link := range f.record(id).Links {
		ids[strings.TrimPrefix(*link.FileName, "[Actor]")] = link.ID
	}
	return ids
}

func (f fixture) markDownloaded(recordID, linkID int64) {
	f.Helper()
	err := f.db.Write(f.Context(), func(tx *store.Tx) error {
		downloadID, err := tx.CreateDownload(f.Context(), store.NewDownload{RecordGroupID: recordID, Status: "completed"})
		if err != nil {
			return err
		}
		itemID, err := tx.CreateDownloadItem(f.Context(), downloadID, linkID)
		if err != nil {
			return err
		}
		return tx.FinishDownloadItem(f.Context(), itemID, "completed", nil, nil)
	})
	if err != nil {
		f.Fatal(err)
	}
}

// checkDownloaded compares the download label of a record that has the id.
func (f fixture) checkDownloaded(id, want string) {
	f.Helper()
	if got := f.record(id).Downloaded; got != want {
		f.Errorf("record %s: downloaded = %s, want %s", id, got, want)
	}
}

// checkNames compares the names of all actors and platforms.
func (f fixture) checkNames(actors, sources []string) {
	f.Helper()
	actorPage, err := f.db.ListActors(f.Context(), store.ActorQuery{Sort: "name_asc"}, 1, 50)
	if err != nil {
		f.Fatal(err)
	}
	sourcePage, err := f.db.ListPlatforms(f.Context(), "", 1, 50)
	if err != nil {
		f.Fatal(err)
	}
	var gotActors, gotSources []string
	for _, actor := range actorPage.Items {
		gotActors = append(gotActors, actor.Name)
	}
	for _, source := range sourcePage.Items {
		gotSources = append(gotSources, source.Name)
	}
	if !reflect.DeepEqual(gotActors, actors) || !reflect.DeepEqual(gotSources, sources) {
		f.Errorf("names: got %q and %q, want %q and %q", gotActors, gotSources, actors, sources)
	}
}

// checkErrors compares the row, type, and raw value of each row-level error.
func (f fixture) checkErrors(importID int64, want ...string) {
	f.Helper()
	rowErrors, err := f.db.ListImportErrors(f.Context(), importID, -1, 0)
	if err != nil {
		f.Fatal(err)
	}
	var got []string
	for _, e := range rowErrors {
		got = append(got, fmt.Sprintf("%d %s %s", *e.RowNumber, e.ErrorType, *e.RawValue))
	}
	if !reflect.DeepEqual(got, want) {
		f.Errorf("errors: got %q, want %q", got, want)
	}
}

func TestImportReadsEveryColumn(t *testing.T) {
	f := newFixture(t)
	result := f.importRows(row("Title", `{"MEGALinks": [
		{"MEGALinks": "https://example.invalid/1", "Size": 2048, "FileNames": "[Actor][Title 1.5].MP4"},
		{"MEGALinks": "https://example.invalid/2", "Size": "64", "FileNames": "[Actor][Title 1.5].m4a\r\n"}]}`,
		"EnterDate", "2026年1月3日", "Remark", "note"))
	if result.Status != "completed" || result.ErrorCSVPath != nil || result.Notes != nil || result.ExtraColumns != nil {
		t.Errorf("got result %+v", result)
	}
	detail := f.record("1")
	if got, want := []string{detail.Actor, *detail.DeliveryDate, detail.Title, *detail.EntryDate, *detail.Note, detail.UploadTitle, detail.Source, *detail.SizeRaw},
		[]string{"Actor", "2026-01-02", "Title", "2026-01-03", "note", "Upload", "Source", "video 1.5 GB, audio 512 MB"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if *detail.SizeBytes != 2<<30 {
		t.Errorf("size = %d", *detail.SizeBytes)
	}
	var got []string
	for _, link := range detail.Links {
		got = append(got, fmt.Sprint(link.LinkOrder, link.MegaURL, link.SizeBytes, *link.FileName, *link.FileType))
	}
	if want := []string{
		fmt.Sprint(int64(1), "https://example.invalid/1", int64(2048), "[Actor][Title 1.5].MP4", ".mp4"),
		fmt.Sprint(int64(2), "https://example.invalid/2", int64(64), "[Actor][Title 1.5].m4a", ".m4a"),
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if records, err := f.db.SearchTitle(t.Context(), "46024", 10); err != nil || len(records) != 1 {
		t.Errorf("the duplicate search text finds %v, %v", records, err)
	}
}

func TestImportReportsColumnsAndErrors(t *testing.T) {
	f := newFixture(t)
	workbooktest.WriteRows(t, f.path(), append(headers[:len(headers):len(headers)], "Stream_New"),
		append(row("One", links("a.mp4")), "x"), nil, row("Two", "{not, \"json", "Remark", "x"), row("Three", links("a.mp4", "b.mp4")))
	result, err := Import(t.Context(), f.db, f.settings, f.path(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(result.ExtraColumns, []string{"Stream_New"}) || *result.Notes != "Extra Excel columns ignored: Stream_New" {
		t.Errorf("got extra columns %q and notes %q", result.ExtraColumns, *result.Notes)
	}
	f.checkStats(result, domain.ImportStats{TotalRows: 3, InsertedGroups: 2, InsertedLinks: 2, ErrorCount: 2})
	f.checkErrors(result.ImportID, `4 mega_json_parse_error {not, "json`, "5 duplicate_url https://example.invalid/a")

	info, err := os.Stat(f.path())
	if err != nil {
		t.Fatal(err)
	}
	stored, err := f.db.GetImport(t.Context(), result.ImportID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != "completed_with_errors" || result.Status != stored.Status || stored.SourcePath != result.SourcePath ||
		!filepath.IsAbs(stored.SourcePath) || *stored.SourceFileSize != info.Size() {
		t.Errorf("got import %+v", stored)
	}

	if want := filepath.Join(f.settings.LogsDir, "import_1_errors.csv"); *result.ErrorCSVPath != want {
		t.Errorf("got CSV path %s, want %s", *result.ErrorCSVPath, want)
	}
	file, err := os.Open(*result.ErrorCSVPath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	lines, err := csv.NewReader(file).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 3 {
		t.Fatalf("the CSV file has %d lines", len(lines))
	}
	if want := []string{"import_id", "row_number", "source_key", "error_type", "message", "raw_value", "created_at"}; !reflect.DeepEqual(lines[0], want) {
		t.Errorf("got CSV header %q", lines[0])
	}
	if line := lines[1]; line[0] != "1" || line[1] != "4" || line[2] != "" || line[3] != "mega_json_parse_error" || line[5] != `{not, "json` || line[6] == "" {
		t.Errorf("got CSV line %q", line)
	}
	if line := lines[2]; line[2] != f.record("2").SourceKey || line[4] != "MEGA URL is already listed in row 2." {
		t.Errorf("got CSV line %q", line)
	}
}

func TestColumnsAreFoundByName(t *testing.T) {
	f := newFixture(t)
	header, cells := []any{" Other ", nil}, []any{"x", "y"}
	for i, value := range row("Title", links("a.mp4")) {
		if name := headers[i].(string); name != unusedHeader {
			header, cells = append(header, strings.ToUpper(name)), append(cells, value)
		}
	}
	workbooktest.WriteRows(t, f.path(), header, cells)
	result, err := Import(t.Context(), f.db, f.settings, f.path(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(result.ExtraColumns, []string{"Other"}) || f.record("1").Title != "Title" {
		t.Errorf("got result %+v", result)
	}
}

func TestRowsWithProblemsAreRowErrors(t *testing.T) {
	for name, c := range map[string]struct {
		column string
		value  any
		want   string
	}{
		"actor":         {"Cv", "  ", "3 required_field_missing actor_raw"},
		"title":         {"title", nil, "3 required_field_missing title"},
		"upload title":  {"Alltitle", "  ", "3 required_field_missing upload_title"},
		"links":         {"MEGALinks", "  ", "3 required_field_missing mega_json"},
		"delivery date": {"Date", " 2026-02-30", "3 date_invalid  2026-02-30"},
		"entry date":    {"EnterDate", 20261301, "3 date_invalid 20261301"},
		"size too large": {"MEGALinks", `{"MEGALinks": [{"MEGALinks": "https://example.invalid/a", "Size": 9223372036854775808}]}`,
			"3 mega_size_invalid 9223372036854775808"},
		"link of another type": {"MEGALinks", `{"MEGALinks": [{"Size" : 1}]}`, `3 mega_link_missing {"Size" : 1}`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			result := f.importRows(row("Kept", links("kept.mp4")), row("Bad", links("bad.mp4"), c.column, c.value))
			f.checkErrors(result.ImportID, c.want)
			f.checkStats(result, domain.ImportStats{TotalRows: 2, InsertedGroups: 1, InsertedLinks: 1, ErrorCount: 1})
		})
	}
}

func TestOptionalColumns(t *testing.T) {
	f := newFixture(t)
	result := f.importRows(row("Title", links(), "Date", nil, "EnterDate", nil, "Planform", " ", "CVSign", nil, "MovieSize", nil, "m4aSize", nil))
	f.checkStats(result, domain.ImportStats{TotalRows: 1, InsertedGroups: 1})
	record := f.record("1")
	if record.DeliveryDate != nil || record.EntryDate != nil || record.Source != "" || record.SizeRaw != nil || record.SizeBytes != nil || len(record.Links) != 0 {
		t.Errorf("got record %+v", record)
	}
	f.checkDownloaded("1", "unknown")
	f.checkNames([]string{"Actor"}, nil)
}

func TestCombineSizes(t *testing.T) {
	for _, c := range []struct {
		video, audio *string
		text         *string
		bytes        *int64
	}{
		{new("1.5 KB"), new("0 MB"), new("video 1.5 KB, audio 0 MB"), new(int64(1536))},
		{new("1.5 KB"), nil, new("video 1.5 KB"), new(int64(1536))},
		{nil, new("2 KB"), new("audio 2 KB"), new(int64(2048))},
		{new("1.5 KB"), new("unreadable"), new("video 1.5 KB, audio unreadable"), nil},
		{nil, nil, nil, nil},
	} {
		if text, bytes := combineSizes(c.video, c.audio); !reflect.DeepEqual(text, c.text) || !reflect.DeepEqual(bytes, c.bytes) {
			t.Errorf("got %s, %s, want %s, %s", mustMarshal(t, text), mustMarshal(t, bytes), mustMarshal(t, c.text), mustMarshal(t, c.bytes))
		}
	}
}

func TestSameWorkbookAgainChangesNothing(t *testing.T) {
	f := newFixture(t)
	rows := [][]any{
		row("Title", links("a.mp4", "b.m4a")), row("No links", links()), row("Undated", links("c.mp4"), "Date", nil),
		row(" title ", links("b.m4a", "d.zip")), // The source key of the first row.
	}
	f.checkStats(f.importRows(rows...), domain.ImportStats{TotalRows: 4, InsertedGroups: 3, InsertedLinks: 4})
	result := f.importRows(rows...)
	f.checkStats(result, domain.ImportStats{TotalRows: 4, UnchangedGroups: 3})
	if want := "Duplicate Excel records merged: 1 source keys, 1 extra rows"; *result.Notes != want {
		t.Errorf("got notes %q, want %q", *result.Notes, want)
	}
	if record := f.record("1"); record.Title != "Title" || len(record.Links) != 3 || record.Links[2].LinkOrder != 3 {
		t.Errorf("got record %+v", record)
	}
}

func TestChangedLinksKeepTheirDownloads(t *testing.T) {
	f := newFixture(t)
	f.importRows(row("Title", links("kept.mp4", "dropped.m4a")))
	kept := f.linkIDs("1")["kept.mp4"]
	f.markDownloaded(1, kept)

	result := f.importRows(row("Title", links("added.par2", "kept.mkv")))
	f.checkStats(result, domain.ImportStats{TotalRows: 1, UpdatedGroups: 1, LinkSetsChanged: 1, InsertedLinks: 1, RemovedLinks: 1})
	if ids := f.linkIDs("1"); len(ids) != 2 || ids["kept.mkv"] != kept {
		t.Errorf("got links %v, want kept.mkv with id %d", ids, kept)
	}
	f.checkDownloaded("1", "partial")
}

func TestGroupFollowsItsLinks(t *testing.T) {
	f := newFixture(t)
	f.importRows(row("Title", links("a.mp4")))
	f.markDownloaded(1, f.linkIDs("1")["a.mp4"])

	f.checkStats(f.importRows(row("Renamed", links("a.mp4"), "Planform", "Other")), domain.ImportStats{TotalRows: 1, UpdatedGroups: 1})
	if record := f.record("1"); record.Title != "Renamed" || record.Source != "Other" {
		t.Errorf("got record %+v", record)
	}
	f.checkDownloaded("1", "all")
	f.checkNames([]string{"Actor"}, []string{"Other"})

	f.checkStats(f.importRows(row("Renamed", links("a.mp4"), "Planform", nil)), domain.ImportStats{TotalRows: 1, UpdatedGroups: 1})
	if source := f.record("1").Source; source != "" {
		t.Errorf("got source %q, want none", source)
	}
	f.checkDownloaded("1", "all")
	f.checkNames([]string{"Actor"}, nil)
}

func TestRowUpdatesTheGroupWithTheMostOfItsLinks(t *testing.T) {
	f := newFixture(t)
	f.importRows(row("One", links("a.mp4", "b.mp4")), row("Two", links("c.mp4", "d.mp4")))
	f.checkStats(f.importRows(row("Three links", links("a.mp4", "c.mp4", "d.mp4")), row("One link", links("b.mp4"))),
		domain.ImportStats{TotalRows: 2, UpdatedGroups: 2, LinkSetsChanged: 2})
	if titles := []string{f.record("1").Title, f.record("2").Title}; !slices.Equal(titles, []string{"One link", "Three links"}) {
		t.Errorf("got titles %q", titles)
	}
}

// The links of a row count more than its source key.
func TestSourceKeyDoesNotTakeTheGroupOfAnotherRow(t *testing.T) {
	f := newFixture(t)
	f.importRows(row("Title", links("a.mp4")))
	f.checkStats(f.importRows(row("Title", links("b.mp4")), row("Renamed", links("a.mp4"))),
		domain.ImportStats{TotalRows: 2, InsertedGroups: 1, UpdatedGroups: 1, InsertedLinks: 1})
	if titles := []string{f.record("1").Title, f.record("2").Title}; !slices.Equal(titles, []string{"Renamed", "Title"}) {
		t.Errorf("got titles %q", titles)
	}
}

func TestSourceKeyPrefersALiveGroupAndThenTheNewest(t *testing.T) {
	f := newFixture(t)
	f.importRows(row("Title", links("a.mp4")))
	f.importRows(row("Renamed", links("a.mp4")), row("Title", links("b.mp4")))
	f.importRows(row("Title", links("a.mp4", "b.mp4"))) // Group 2 keeps the same source key, but is removed.
	f.importRows(row("Title", links("c.mp4")))
	if ids := f.linkIDs("1"); len(ids) != 1 || ids["c.mp4"] == 0 {
		t.Errorf("got links %v of the live group", ids)
	}
	f.importRows(row("Other", links("other.mp4")))
	f.importRows(row("Title", links("d.mp4")))
	if ids := f.linkIDs("2"); len(ids) != 1 || ids["d.mp4"] == 0 {
		t.Errorf("got links %v of the newest group", ids)
	}
}

func TestEditsWithoutAnotherSourceKeyAreStored(t *testing.T) {
	f := newFixture(t)
	f.importRows(row("Title", links("a.mp4", "b.mp4")))
	updated := domain.ImportStats{TotalRows: 1, UpdatedGroups: 1}
	f.checkStats(f.importRows(row("Title", links("a.mp4", "b.mp4"), "Remark", "edited", "MovieSize", "3 GB", "m4aSize", nil, "CVSign", "99999 - Actor")), updated)
	if record := f.record("1"); *record.Note != "edited" || *record.SizeRaw != "video 3 GB" || *record.SizeBytes != 3<<30 {
		t.Errorf("got record %+v", record)
	}
	if records, err := f.db.SearchTitle(t.Context(), "99999", 10); err != nil || len(records) != 1 {
		t.Errorf("the edited search text finds %v, %v", records, err)
	}

	f.importRows(row("Title", links("a.mp4", "b.mp4")))
	updated.LinkSetsChanged = 1
	for _, megaJSON := range []string{
		links("b.mp4", "a.mp4"), links("b.mp4", "a.zip"), strings.ReplaceAll(links("b.mp4", "a.zip"), "1024", "4096"),
	} {
		f.checkStats(f.importRows(row("Title", megaJSON)), updated)
	}
	var got []string
	for _, link := range f.record("1").Links {
		got = append(got, fmt.Sprint(link.LinkOrder, " ", *link.FileName, " ", *link.FileType, " ", link.SizeBytes))
	}
	if want := []string{"1 [Actor]b.mp4 .mp4 4096", "2 [Actor]a.zip .zip 4096"}; !slices.Equal(got, want) {
		t.Errorf("got links %q, want %q", got, want)
	}
}

func TestActorsDifferByLetterCase(t *testing.T) {
	f := newFixture(t)
	f.importRows(row("One", links("a.mp4")), row("Two", links("b.mp4"), "Cv", "ACTOR"))
	f.checkNames([]string{"Actor", "ACTOR"}, []string{"Source"})
}

func TestGroupKeepsItsSourceKeyWithoutItsLinks(t *testing.T) {
	f := newFixture(t)
	f.importRows(row("Title", links("a.mp4")))
	f.markDownloaded(1, f.linkIDs("1")["a.mp4"])

	f.checkStats(f.importRows(row("Title", links())), domain.ImportStats{TotalRows: 1, UpdatedGroups: 1, LinkSetsChanged: 1, RemovedLinks: 1})
	f.checkDownloaded("1", "unknown")
	f.checkStats(f.importRows(row("Title", links("a.mp4"))), domain.ImportStats{TotalRows: 1, UpdatedGroups: 1, LinkSetsChanged: 1})
	f.checkDownloaded("1", "all")
	f.checkStats(f.importRows(row("Title", links("b.mp4"))),
		domain.ImportStats{TotalRows: 1, UpdatedGroups: 1, LinkSetsChanged: 1, InsertedLinks: 1, RemovedLinks: 1})
	f.checkDownloaded("1", "none")
}

func TestMissingRowsAreRemovedAndRestored(t *testing.T) {
	f := newFixture(t)
	stays := row("Stays", links("stays.mp4"))
	goes := row("Goes", links("goes.mp4"), "Cv", "Gone", "Planform", "Gone Source")
	f.importRows(stays, goes, row("Goes too", links(), "Cv", "Liked"))
	f.markDownloaded(2, f.linkIDs("2")["goes.mp4"])
	liked, err := f.db.SearchActors(t.Context(), "Liked", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Write(t.Context(), func(tx *store.Tx) error { return tx.SetActorFavorite(t.Context(), liked[0].ID, true) }); err != nil {
		t.Fatal(err)
	}

	f.checkStats(f.importRows(stays), domain.ImportStats{TotalRows: 1, UnchangedGroups: 1, RemovedGroups: 2, RemovedLinks: 1})
	if _, err := f.db.GetRecord(t.Context(), "2"); err == nil {
		t.Error("the removed record is still visible")
	}
	f.checkNames([]string{"Actor", "Liked"}, []string{"Source"})

	f.checkStats(f.importRows(stays, goes), domain.ImportStats{TotalRows: 2, UpdatedGroups: 1, UnchangedGroups: 1, LinkSetsChanged: 1})
	f.checkDownloaded("2", "all")
	f.checkNames([]string{"Actor", "Gone", "Liked"}, []string{"Gone Source", "Source"})
}

// Every row counts, whatever size the sheet declares: an unread row would remove its record.
func TestRowsOutsideTheDeclaredSizeAreImported(t *testing.T) {
	f := newFixture(t)
	rows := [][]any{headers}
	for i := range 20 {
		rows = append(rows, row(fmt.Sprint("Title ", i), links(fmt.Sprint(i, ".mp4"))))
	}
	f.checkStats(f.importRows(rows[1:]...), domain.ImportStats{TotalRows: 20, InsertedGroups: 20, InsertedLinks: 20})
	for _, dimension := range []string{"A1:L5", "A1:C21", "A1"} {
		workbooktest.WriteRowsDeclaring(t, f.path(), dimension, rows...)
		result, err := Import(t.Context(), f.db, f.settings, f.path(), Options{})
		if err != nil {
			t.Fatal(dimension, err)
		}
		f.checkStats(result, domain.ImportStats{TotalRows: 20, UnchangedGroups: 20})
	}
}

func TestLargeRemovalNeedsPermission(t *testing.T) {
	f := newFixture(t)
	library := func(from, to int) [][]any {
		rows := [][]any{headers}
		for i := from; i < to; i++ {
			rows = append(rows, row(fmt.Sprint("Title ", i), links(fmt.Sprint(i, ".mp4"))))
		}
		return rows
	}
	importRows := func(options Options, rows [][]any) (domain.ImportStats, error) {
		t.Helper()
		workbooktest.WriteRows(t, f.path(), rows...)
		result, err := Import(t.Context(), f.db, f.settings, f.path(), options)
		if err != nil {
			return domain.ImportStats{}, err
		}
		return result.Stats, nil
	}
	accept := func(options Options, rows [][]any, removed int64) {
		t.Helper()
		stats, err := importRows(options, rows)
		if err != nil || stats.RemovedGroups != removed {
			t.Fatalf("removed %d records, %v, want %d", stats.RemovedGroups, err, removed)
		}
	}
	refuse := func(rows [][]any, removed, active int64) {
		t.Helper()
		before, err := f.db.ListGroups(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		_, err = importRows(Options{}, rows)
		refusal, ok := errors.AsType[*domain.LargeRemovalError](err)
		if !ok || *refusal != (domain.LargeRemovalError{Removed: removed, Active: active}) || !domain.IsUserError(err) {
			t.Fatalf("got %v, want a refusal to remove %d of %d", err, removed, active)
		}
		after, err := f.db.ListGroups(t.Context())
		if err != nil || !reflect.DeepEqual(before, after) {
			t.Errorf("the refused import changed the library: %v", err)
		}
		imports, err := f.db.ListImports(t.Context(), "", 1, 0)
		if err != nil || len(imports) != 1 || imports[0].Status != "failed" {
			t.Errorf("got imports %+v, %v, want a failed one", imports, err)
		}
	}

	accept(Options{}, library(0, 20), 0)
	accept(Options{}, library(0, 18), 2) // Exactly a tenth.
	refuse(library(0, 16), 2, 18)        // Records that are gone already do not count.
	refuse(library(18, 40), 18, 18)      // New and returning records do not make up for it.
	accept(Options{AllowLargeRemoval: true}, library(0, 16), 2)

	edited := library(0, 16)
	for i, row := range edited[1:] {
		row[slices.Index(headers, any("Stream_title"))] = fmt.Sprint("Edited ", i)
	}
	accept(Options{}, edited, 0) // The records follow their links.
}

func TestLinksMoveBetweenRows(t *testing.T) {
	f := newFixture(t)
	f.importRows(row("First", links("first.mp4", "moving.mp4")), row("Second", links("second.mp4")))
	moving := f.linkIDs("1")["moving.mp4"]
	f.markDownloaded(1, moving)

	result := f.importRows(row("First", links("first.mp4")), row("Second", links("second.mp4", "moving.mp4")))
	f.checkStats(result, domain.ImportStats{TotalRows: 2, UpdatedGroups: 2, LinkSetsChanged: 2})
	if ids := f.linkIDs("2"); ids["moving.mp4"] != moving {
		t.Errorf("got links %v, want moving.mp4 with id %d", ids, moving)
	}
	f.checkDownloaded("1", "none")
	f.checkDownloaded("2", "partial")
}

func TestRepeatedURLStaysOnTheFirstRow(t *testing.T) {
	f := newFixture(t)
	result := f.importRows(row("One", links("shared.mp4")), row("Two", links("shared.mp4", "own.mp4")), row("Three", links("shared.mp4")))
	f.checkStats(result, domain.ImportStats{TotalRows: 3, InsertedGroups: 2, InsertedLinks: 2, ErrorCount: 2})
	f.checkErrors(result.ImportID, "3 duplicate_url https://example.invalid/shared", "4 duplicate_url https://example.invalid/shared")
	if links := f.record("2").Links; len(links) != 1 || links[0].LinkOrder != 1 {
		t.Errorf("got links %+v", links)
	}
}

func TestUnreadableSourcesFail(t *testing.T) {
	f := newFixture(t)
	f.importRows(row("Title", links("a.mp4")))
	missing := append([]any{"Other"}, headers[1:len(headers)-1]...)
	for i, c := range []struct {
		rows [][]any
		want string
	}{
		{[][]any{headers}, "Workbook has no valid rows, so the library was left unchanged."},
		{[][]any{missing}, "Missing required Excel columns: Stream_Cv, Stream_m4aSize"},
		{[][]any{append(headers[:len(headers):len(headers)], "stream_cv")}, "Duplicate Excel header for field actor_raw: stream_cv"},
		{nil, "Workbook has no header row."},
		{nil, "Workbook cannot be read: "},
	} {
		workbooktest.WriteRows(t, f.path(), c.rows...)
		if strings.HasSuffix(c.want, ": ") {
			if err := os.WriteFile(f.path(), []byte("text"), 0o666); err != nil {
				t.Fatal(err)
			}
		}
		_, err := Import(t.Context(), f.db, f.settings, f.path(), Options{})
		if _, ok := errors.AsType[*domain.ValidationError](err); !ok || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("got error %v, want %s", err, c.want)
			continue
		}
		stored, getErr := f.db.GetImport(t.Context(), int64(i)+2)
		if getErr != nil {
			t.Fatal(getErr)
		}
		if stored.Status != "failed" || stored.FinishedAt == nil || *stored.Notes != err.Error() {
			t.Errorf("got import %+v", stored)
		}
	}
	f.checkDownloaded("1", "none") // The library is as it was.
}

func TestRefusedFilesLeaveNoImport(t *testing.T) {
	f := newFixture(t)
	_, err := Import(t.Context(), f.db, f.settings, f.path(), Options{})
	if _, ok := errors.AsType[*domain.NotFoundError](err); !ok || !strings.HasPrefix(err.Error(), "Import source does not exist: ") {
		t.Errorf("got error %v for a missing file", err)
	}
	path := filepath.Join(f.directory, "export.CSV")
	if err := os.WriteFile(path, nil, 0o666); err != nil {
		t.Fatal(err)
	}
	_, err = Import(t.Context(), f.db, f.settings, path, Options{})
	if _, ok := errors.AsType[*domain.ValidationError](err); !ok || err.Error() != "Unsupported import file extension: .csv" {
		t.Errorf("got error %v for another extension", err)
	}
	if count, err := f.db.CountImports(t.Context(), ""); err != nil || count != 0 {
		t.Errorf("got %d imports, %v", count, err)
	}
}

func TestCanceledImportFails(t *testing.T) {
	for _, phase := range []string{"Reading", "Writing"} {
		t.Run(phase, func(t *testing.T) {
			f := newFixture(t)
			workbooktest.WriteRows(t, f.path(), headers, row("One", links("a.mp4")), row("Two", links("b.mp4")))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			_, err := Import(ctx, f.db, f.settings, f.path(), Options{Progress: func(p domain.ImportProgress) {
				if p.Phase == phase {
					cancel()
				}
			}})
			if !errors.Is(err, context.Canceled) {
				t.Errorf("got error %v", err)
			}
			stored, err := f.db.GetImport(t.Context(), 1)
			if err != nil {
				t.Fatal(err)
			}
			if groups, err := f.db.ListGroups(t.Context()); stored.Status != "failed" || err != nil || len(groups) != 0 {
				t.Errorf("got import %+v and %d groups, %v", stored, len(groups), err)
			}
		})
	}
}

func TestProgressIsReportedInSteps(t *testing.T) {
	var got []string
	reporter := progressReporter{report: func(p domain.ImportProgress) {
		got = append(got, fmt.Sprintf("%s %d/%d", p.Phase, p.CompletedRows, *p.TotalRows))
	}}
	reporter.update("Reading", 0, 1000)
	for row := range int64(1000) {
		reporter.update("Reading", row+1, 1000)
	}
	reporter.update("Writing", 1001, 2000)
	reporter.update("Writing", 1002, 2000)
	if len(got) != 202 || got[1] != "Reading 5/1000" || got[200] != "Reading 1000/1000" || got[201] != "Writing 1001/2000" {
		t.Errorf("got %d reports: %q", len(got), got)
	}

	// A sheet can hold more rows than it declares.
	got = nil
	for row := range int64(100_000) {
		reporter.update("Reading", row+1, 10)
	}
	if len(got) > 2000 || got[0] != "Reading 1/10" || !strings.HasPrefix(got[len(got)-1], "Reading 99") || strings.HasSuffix(got[len(got)-1], "/10") {
		t.Errorf("got %d reports, from %q to %q", len(got), got[0], got[len(got)-1])
	}
}

// TestUnusualJSON has input that makes the Python importer fail as a whole, or that it
// stores in the notation of Python.
func TestUnusualJSON(t *testing.T) {
	for text, want := range map[string]string{
		`{"MEGALinks": [{"MEGALinks": "https://example.invalid/a", "Size": Infinity}]}`:                     "mega_size_invalid: null",
		`{"MEGALinks": [{"MEGALinks": "https://example.invalid/a", "Size": 1e999}]}`:                        `mega_size_invalid: "1e999"`,
		`{"MEGALinks": [{"MEGALinks": "https://example.invalid/a", "Size": "9223372036854775808"}]}`:        `mega_size_invalid: "9223372036854775808"`,
		`{"MEGALinks": [{"MEGALinks": "https://example.invalid/a", "Size": true}]}`:                         `mega_size_invalid: "true"`,
		`{"MEGALinks": [{"MEGALinks": "https://example.invalid/a", "Size": [1, 2]}]}`:                       `mega_size_invalid: "[1, 2]"`,
		`{"MEGALinks": [{"MEGALinks": null, "Size": NaN, "FileNames": "\"NaN"}]}`:                           `mega_link_missing: "{\"MEGALinks\": null, \"Size\": null, \"FileNames\": \"\\\"NaN\"}"`,
		`{"MEGALinks": [{"MEGALinks": "https://example.invalid/a", "Size": 1, "FileNames": "\ud83d.mp4"}]}`: "\ufffd.mp4",
		`{"MEGALinks": [,]}`: `mega_json_parse_error: "{\"MEGALinks\": [,]}"`,
	} {
		links, err := parseLinks(text)
		var got string
		if err != nil {
			got = err.ErrorType + ": " + mustMarshal(t, err.RawValue)
		} else {
			got = *links[0].FileName
		}
		if got != want {
			t.Errorf("%s: got %s, want %s", text, got, want)
		}
	}
}
