// Package apptest prepares a throwaway working directory for tests of the whole program.
package apptest

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/mega/megatest"
	"github.com/yexca/recordtree/internal/workbook/workbooktest"
)

// Environment is a working directory with a configuration that uses a fake MEGAcmd. It has no
// library yet.
type Environment struct {
	Dir  string // Absolute path of the working directory.
	Fake *megatest.Fake
	t    testing.TB
}

// Setup creates an environment and changes to its directory for the length of the test, which
// therefore cannot run in parallel. Call megatest.Main from TestMain.
func Setup(t testing.TB) *Environment {
	t.Helper()
	dir, err := config.AbsolutePath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	e := &Environment{Dir: dir, Fake: megatest.Install(t), t: t}
	e.Configure(func(settings *config.Config) {
		settings.MegaGet = e.Fake.Command("mega-get")
		settings.MegaWhoami = e.Fake.Command("mega-whoami")
		settings.MegaLogin = e.Fake.Command("mega-login")
		settings.MegaLogout = e.Fake.Command("mega-logout")
		settings.SafetyMarginMinMB = 0 // The disk of the test machine may be full.
	})
	return e
}

// Configure changes the configuration file.
func (e *Environment) Configure(change func(settings *config.Config)) {
	e.t.Helper()
	path := filepath.Join(e.Dir, filepath.FromSlash(config.DefaultPath))
	if _, err := config.Ensure(path); err != nil {
		e.t.Fatal(err)
	}
	settings, err := config.Load(path)
	if err != nil {
		e.t.Fatal(err)
	}
	change(&settings)
	if _, err := config.Save(path, settings); err != nil {
		e.t.Fatal(err)
	}
}

// Copy returns another folder with the same configuration and library, for another program that
// works like the one under test.
func (e *Environment) Copy() (dir string) {
	e.t.Helper()
	dir, err := config.AbsolutePath(e.t.TempDir())
	if err != nil {
		e.t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "config"), 0o777); err != nil {
		e.t.Fatal(err)
	}
	settings, err := os.ReadFile(filepath.Join(e.Dir, "config", "config.toml"))
	if err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config", "config.toml"), settings, 0o666); err != nil {
		e.t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(e.Dir, "config", "recordtree.sqlite3"))
	if err != nil {
		e.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("VACUUM INTO ?", filepath.Join(dir, "config", "recordtree.sqlite3")); err != nil {
		e.t.Fatal(err)
	}
	return dir
}

// Script sets what mega-get does for each link of the sample, with a logged-in account.
func (e *Environment) Script(replies map[string]megatest.Reply) {
	e.t.Helper()
	e.Fake.SetScript(megatest.Script{Whoami: megatest.Reply{Stdout: "Account: test\n"}, Get: replies})
}

// Link returns the MEGA link of a file of the sample. Files are numbered from 1.
func Link(number int) string { return fmt.Sprint("https://example.invalid/file/", number) }

// Record is one row of a workbook. Files hold the links from FirstFile on.
type Record struct {
	Actor, Date, Title, Source string
	FirstFile                  int
	Files                      []string // File types, such as "mp4".
}

// Sample is a small library. In a new database, its records and actors get their ids in this
// order.
func Sample() []Record {
	return []Record{
		{"API Actor", "2026-01-02", "API ASMR title", "niconico", 1, []string{"mp4", "m4a", "par2"}},
		{"夜空みらい", "2026-01-05", "図書館の静かな夜 ［前編］", "ツイキャス", 4, []string{"mp4"}},
		{"alpha", "2026-02-01", "Beta [draft] title", "niconico", 5, []string{"zip", "txt"}},
		{"夜空みらい", "2025-12-31", "年末の雑談", "", 7, []string{"mp4", "m4a"}},
	}
}

// Larger returns the sample with more records behind it, so that an import can leave one out without
// being refused.
func Larger() []Record {
	records := Sample()
	for i := range 10 {
		records = append(records, Record{"Other actor", fmt.Sprintf("2024-05-%02d", i+1), fmt.Sprint("Other title ", i), "YouTube", 40 + i, []string{"mp4"}})
	}
	return records
}

// WriteWorkbook writes the export of a library to a file of the working directory and returns its
// path.
func (e *Environment) WriteWorkbook(name string, records []Record) string {
	e.t.Helper()
	rows := [][]any{{
		"Stream_Cv", "Stream_Date", "Stream_title", "Stream_EnterDate", "Stream_Remark", "Stream_Alltitle", "Stream_CVSign", "Stream_Planform",
		"Stream_MEGALinks", "Stream_telegram_Link", "Stream_MovieSize", "Stream_m4aSize",
	}}
	for _, record := range records {
		links := make([]string, len(record.Files))
		for i, fileType := range record.Files {
			number := record.FirstFile + i
			links[i] = fmt.Sprintf(`{"MEGALinks": "%s", "Size": %d, "FileNames": "file %d.%s"}`, Link(number), 100*number, number, fileType)
		}
		var source any
		if record.Source != "" {
			source = record.Source
		}
		rows = append(rows, []any{
			record.Actor, record.Date, record.Title, record.Date, nil, "Upload", "46024 - " + record.Actor, source,
			`{"MEGALinks": [` + strings.Join(links, ", ") + `]}`, `{"telegram": []}`, "1.5 GB", "512 MB",
		})
	}
	path := filepath.Join(e.Dir, name)
	workbooktest.WriteRows(e.t, path, rows...)
	return path
}
