package app

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yexca/recordtree/internal/app/apptest"
	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/mega/megatest"
	"github.com/yexca/recordtree/internal/store"
)

func TestMain(m *testing.M) { megatest.Main(m) }

func newTestApp(t testing.TB) *App {
	t.Helper()
	a := New()
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	return a
}

// setup returns an App with the sample library.
func setup(t testing.TB) (*apptest.Environment, *App) {
	t.Helper()
	e, a := apptest.Setup(t), newTestApp(t)
	if _, err := a.Import(t.Context(), e.WriteWorkbook("sample.xlsx", apptest.Sample()), ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	return e, a
}

func equal(t testing.TB, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\ngot  %+v\nwant %+v", what, got, want)
	}
}

func wantError[E error](t testing.TB, err error, text string) {
	t.Helper()
	if _, ok := errors.AsType[E](err); !ok || !strings.Contains(err.Error(), text) {
		t.Errorf("got error %T %v, want %T containing %q", err, err, *new(E), text)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestInitCreatesWhatIsMissing(t *testing.T) {
	dir, err := config.AbsolutePath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	a := newTestApp(t)
	want := domain.InitResult{
		ConfigPath: filepath.Join(dir, "config", "config.toml"), DatabasePath: filepath.Join(dir, "config", "recordtree.sqlite3"),
		DownloadsDir: filepath.Join(dir, "downloads"), LogsDir: filepath.Join(dir, "config", "logs"), CacheDir: filepath.Join(dir, "cache"),
		SchemaVersion: "3",
	}
	for range 2 {
		result, err := a.Init(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "result", result, want)
	}
	for _, path := range []string{want.ConfigPath, want.DatabasePath, want.DownloadsDir, want.LogsDir, want.CacheDir} {
		if !exists(path) {
			t.Errorf("%s is missing", path)
		}
	}
}

// A download of this process can still run when the WebUI initializes the library again.
func TestInitMarksOnlyDownloadsOfEarlierProcessesInterrupted(t *testing.T) {
	_, a := setup(t)
	unfinished := func() int64 {
		library, err := a.library(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var id int64
		err = library.db.Write(t.Context(), func(tx *store.Tx) (err error) {
			id, err = tx.CreateDownload(t.Context(), store.NewDownload{RecordGroupID: 1, Status: "running"})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	status := func(id int64) string {
		download, err := a.GetDownload(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return download.Status
	}
	initialize := func() {
		if _, err := a.Init(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	earlier := unfinished()
	initialize()
	running := unfinished()
	initialize()
	equal(t, "statuses", []string{status(earlier), status(running)}, []string{"interrupted", "running"})
}

func TestMissingDatabaseIsReportedAndNotCreated(t *testing.T) {
	e, a := apptest.Setup(t), newTestApp(t)
	path := filepath.Join(e.Dir, "config", "recordtree.sqlite3")
	message := "Database file does not exist: " + path
	ctx := t.Context()
	for name, call := range map[string]func() error{
		"stats":     func() error { _, err := a.Stats(ctx); return err },
		"favorite":  func() error { _, err := a.SetActorFavorite(ctx, 1, true); return err },
		"plan":      func() error { _, err := a.PlanDownload(ctx, DownloadRequest{Record: "1"}); return err },
		"backup":    func() error { _, err := a.Backup(ctx); return err },
		"vacuum":    func() error { _, err := a.Vacuum(ctx); return err },
		"integrity": func() error { _, err := a.CheckIntegrity(ctx); return err },
		"summary":   func() error { _, err := a.MaintenanceSummary(ctx); return err },
	} {
		t.Run(name, func(t *testing.T) { wantError[*domain.ConfigError](t, call(), message) })
	}
	result, err := a.Doctor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "database check", result.Checks[1], domain.DoctorCheck{Name: "database", Status: "fail", Message: message})
	if exists(path) {
		t.Error("the database file was created")
	}
}

func TestUnsupportedDatabaseIsRejectedAndNotChanged(t *testing.T) {
	e, a := setup(t)
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.Dir, "config", "recordtree.sqlite3")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("UPDATE schema_meta SET value = '99' WHERE key = 'schema_version'")
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Init(t.Context())
	wantError[*domain.ConfigError](t, err, "99")
	_, err = a.Stats(t.Context())
	wantError[*domain.ConfigError](t, err, "99")
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(before, after) {
		t.Error("the database changed")
	}
}

// The configuration file is the interface for changing the library by hand.
func TestAnotherDatabaseInTheConfigurationIsUsed(t *testing.T) {
	e, a := setup(t)
	records := func() int64 {
		stats, err := a.Stats(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return stats.TotalRecordGroups
	}
	first := records()
	e.Configure(func(settings *config.Config) {
		settings.DatabasePath = filepath.Join(e.Dir, "other", "library.sqlite3")
	})
	if _, err := a.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	second := records()
	e.Configure(func(settings *config.Config) { settings.DatabasePath = config.Default().DatabasePath })
	equal(t, "records", []int64{first, second, records()}, []int64{4, 0, 4})
}

func TestImportRefusesAWrongPathBeforeItCreatesALibrary(t *testing.T) {
	e, a := apptest.Setup(t), newTestApp(t)
	_, err := a.Import(t.Context(), filepath.Join(e.Dir, "missing.xlsx"), ImportOptions{})
	wantError[*domain.NotFoundError](t, err, "missing.xlsx")
	if exists(filepath.Join(e.Dir, "config", "recordtree.sqlite3")) {
		t.Error("a library was created")
	}
}

func TestFavoriteIsKept(t *testing.T) {
	_, a := setup(t)
	changed, err := a.SetActorFavorite(t.Context(), 1, true)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := a.GetActor(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if !changed.IsFavorite || !stored.IsFavorite {
		t.Errorf("got %+v and %+v", changed, stored)
	}
	_, err = a.SetActorFavorite(t.Context(), 999, true)
	wantError[*domain.NotFoundError](t, err, "999")
}

func TestIDsBelowOneAreInvalid(t *testing.T) {
	_, a := setup(t)
	ctx := t.Context()
	for want, call := range map[string]func() error{
		"Import id must be at least 1.":   func() error { _, err := a.ListImportErrors(ctx, 0, 1, 10); return err },
		"Download id must be at least 1.": func() error { _, err := a.ListDownloadItems(ctx, -1); return err },
		"Record id must be at least 1.": func() error {
			_, err := a.ListDownloads(ctx, DownloadFilter{RecordID: new(int64(0))}, 1, 10)
			return err
		},
	} {
		wantError[*domain.ValidationError](t, call(), want)
	}
}

func TestSettingsAreCheckedAndSaved(t *testing.T) {
	e, a := setup(t)
	path := filepath.Join(e.Dir, "config", "config.toml")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	valid := DownloadSettings{
		MaxConcurrentDownloads: 8, FolderTemplate: "/{source}//{actor_safe_name}/{record_group_id}/", SafetyMarginPercent: 7,
		MinimumFreeSpaceMB: 2048, IncludePar2ByDefault: true,
	}
	for name, change := range map[string]func(*DownloadSettings){
		"Safety margin percent":    func(s *DownloadSettings) { s.SafetyMarginPercent = -1 },
		"Minimum free space":       func(s *DownloadSettings) { s.MinimumFreeSpaceMB = -1 },
		"unknown":                  func(s *DownloadSettings) { s.FolderTemplate = "{unknown}" },
		"max_concurrent_downloads": func(s *DownloadSettings) { s.MaxConcurrentDownloads = 9 },
	} {
		changed := valid
		change(&changed)
		if _, err := a.UpdateDownloadSettings(changed); !domain.IsUserError(err) || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: got error %v", name, err)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "file after invalid changes", string(after), string(before))

	saved, err := a.UpdateDownloadSettings(valid)
	if err != nil {
		t.Fatal(err)
	}
	valid.FolderTemplate = "{source}/{actor_safe_name}/{record_group_id}"
	equal(t, "download settings", saved.Download, valid)
	equal(t, "folder", saved.Paths.Downloads, "downloads")
	limit, err := a.DownloadConcurrency()
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "limit", limit, int64(8))
	// MEGAcmd is not on the page, so it stays.
	settings, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "mega-get", settings.MegaGet, e.Fake.Command("mega-get"))
}

func TestSettingsListTheTemplateVariablesInOrder(t *testing.T) {
	apptest.Setup(t)
	settings, err := newTestApp(t).Settings()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	position := -1
	for _, variable := range domain.DownloadTemplateVariables() {
		next := strings.Index(string(data), fmt.Sprintf("%q:", variable.Name))
		if next <= position {
			t.Errorf("%s is missing or out of order in %s", variable.Name, data)
		}
		position = next
	}
}

func TestUploadNamesAreCleaned(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"export.xlsx":                      "export.xlsx",
		"../unsafe fixture.XLSX":           "unsafe fixture.XLSX",
		"記録 2026.xlsm":                     "_ 2026.xlsm",
		"a&b;$(c)%PATH%.xlsx":              "a_b_c_PATH_.xlsx",
		" .hidden.xlsx. ":                  "hidden.xlsx",
		"notes.txt":                        "Unsupported import file extension: .txt. Allowed: .xlsm, .xlsx",
		"export":                           "Unsupported import file extension: (none). Allowed: .xlsm, .xlsx",
		"...":                              "Uploaded file must have a usable filename.",
		"":                                 "Uploaded file must have a filename.",
		filepath.Join("a", "b", "in.xlsx"): "in.xlsx",
	} {
		got, err := cleanUploadName(name)
		if err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", name, got, want)
		}
	}
}

func TestUploadIsSavedOrLeavesNothing(t *testing.T) {
	e := apptest.Setup(t)
	a := newTestApp(t)
	folder := filepath.Join(e.Dir, "cache", "uploads")
	_, err := a.SaveUpload("notes.txt", strings.NewReader("text"))
	wantError[*domain.ValidationError](t, err, "Unsupported")
	if exists(folder) {
		t.Error("the folder was created for a refused file")
	}
	path, err := a.SaveUpload("export.xlsx", strings.NewReader("content"))
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "content", string(content), "content")
	equal(t, "folder", filepath.Dir(path), folder)

	_, err = a.SaveUpload("export.xlsx", brokenReader{})
	wantError[*domain.ValidationError](t, err, "did not arrive completely")
	files, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Errorf("got %d files, want only the complete one", len(files))
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, errors.New("connection lost") }

func TestDoctorReportsMegaProblems(t *testing.T) {
	e, a := setup(t)
	doctor := func() (statuses map[string]string, ok bool) {
		result, err := a.Doctor(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		statuses = map[string]string{}
		for _, check := range result.Checks {
			statuses[check.Name] = check.Status
		}
		return statuses, result.OK()
	}
	want := map[string]string{
		"config": "pass", "database": "pass", "schema": "pass", "downloads_dir": "pass", "logs_dir": "pass", "cache_dir": "pass",
		"mega-whoami": "pass", "mega-get": "pass", "mega_login": "pass",
	}
	statuses, ok := doctor()
	equal(t, "checks", statuses, want)
	equal(t, "ok", ok, true)

	e.Fake.SetScript(megatest.Script{Whoami: megatest.Reply{Stderr: "Not logged in.\n", Exit: 57}})
	want["mega_login"] = "fail"
	statuses, ok = doctor()
	equal(t, "checks without a login", statuses, want)
	equal(t, "ok", ok, false)

	e.Configure(func(settings *config.Config) { settings.MegaWhoami = e.Fake.Command("missing") })
	want["mega-whoami"], want["mega_login"] = "fail", "warn"
	statuses, _ = doctor()
	equal(t, "checks without mega-whoami", statuses, want)
}

func TestDoctorReportsAnInvalidConfiguration(t *testing.T) {
	e, a := setup(t)
	if err := os.WriteFile(filepath.Join(e.Dir, "config", "config.toml"), []byte("downloads ="), 0o666); err != nil {
		t.Fatal(err)
	}
	result, err := a.Doctor(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Checks) != 1 || result.Checks[0].Name != "config" || result.OK() {
		t.Errorf("got %+v, want only a failed config check", result)
	}
}

func TestBackupIsACompleteLibrary(t *testing.T) {
	e, a := setup(t)
	backup, err := a.Backup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// A file that only looks like a backup, and an older one.
	folder := filepath.Dir(backup.Path)
	for _, name := range []string{"notes.txt", "recordtree-20200101T000000Z.sqlite3"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("x"), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(folder, "recordtree-20200101T000000Z.sqlite3"), old, old); err != nil {
		t.Fatal(err)
	}
	summary, err := a.MaintenanceSummary(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(summary.Backups) != 2 || summary.LatestBackup.Path != backup.Path || summary.Backups[1].CreatedAt != "2020-01-01T00:00:00Z" {
		t.Errorf("got backups %+v", summary.Backups)
	}
	if !summary.OK || summary.DatabaseSizeBytes == nil || *summary.DatabaseSizeBytes == 0 {
		t.Errorf("got summary %+v", summary)
	}

	e.Configure(func(settings *config.Config) { settings.DatabasePath = backup.Path })
	stats, err := a.Stats(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "records in the backup", stats.TotalRecordGroups, int64(4))
}

func TestBackupPathStaysInTheFolder(t *testing.T) {
	_, a := setup(t)
	backup, err := a.Backup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	path, err := a.BackupPath(filepath.Base(backup.Path))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "path", path, backup.Path)
	for _, name := range []string{"recordtree.sqlite3", "recordtree-x/../../recordtree-.sqlite3", "", "recordtree-1.sqlite3.partial"} {
		_, err := a.BackupPath(name)
		wantError[*domain.ValidationError](t, err, "Backup filename")
	}
	_, err = a.BackupPath("recordtree-20200101T000000Z.sqlite3")
	wantError[*domain.NotFoundError](t, err, "Backup not found")
}

func TestMaintenanceActions(t *testing.T) {
	_, a := setup(t)
	for name, action := range map[string]func(context.Context) (domain.MaintenanceActionResult, error){"analyze": a.Analyze, "vacuum": a.Vacuum} {
		result, err := action(t.Context())
		if err != nil || !result.OK || result.StartedAt > result.FinishedAt {
			t.Errorf("%s: got %+v, %v", name, result, err)
		}
	}
	integrity, err := a.CheckIntegrity(t.Context())
	if err != nil || !integrity.OK || integrity.QuickCheck != "ok" {
		t.Errorf("integrity: got %+v, %v", integrity, err)
	}
	orphans, err := a.CountOrphans(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "orphans", orphans, domain.OrphanReport{OK: true})
}
