package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yexca/recordtree/internal/app"
	"github.com/yexca/recordtree/internal/config"
)

// write creates a file with its folder.
func write(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("keep"), 0o666); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyADemoIsReset(t *testing.T) {
	repository := t.TempDir()
	t.Chdir(repository)
	files := []string{filepath.Join("config", "recordtree.sqlite3"), filepath.Join("config", workbookName), filepath.Join("other", "file.txt")}
	for _, file := range files {
		write(t, file)
	}
	for _, root := range []string{".", "config", filepath.Join("config", "demo"), "other"} {
		if err := enter(repository, root, true); err == nil {
			t.Errorf("%s was accepted", root)
		}
	}
	for _, file := range files {
		if _, err := os.Stat(filepath.Join(repository, file)); err != nil {
			t.Errorf("%s is lost: %v", file, err)
		}
	}
	if _, err := os.Stat(filepath.Join("config", "demo")); err == nil {
		t.Error("a refused folder was created")
	}

	write(t, filepath.Join("demo", workbookName))
	write(t, filepath.Join("demo", "old.txt"))
	if err := enter(repository, "demo", true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("old.txt"); err == nil {
		t.Error("the demo was not reset")
	}
}

func TestDemoHasALibraryAndNoRealMegaCmd(t *testing.T) {
	t.Chdir(t.TempDir())
	if _, err := run(t.Context(), []string{"--records", "60"}); err != nil {
		t.Fatal(err)
	}
	service := app.New()
	defer service.Close()
	stats, err := service.Stats(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if stats.TotalRecordGroups != 60 || stats.InactiveLinkCount == 0 || stats.DownloadedAll == 0 || stats.DownloadedPartial == 0 ||
		stats.DownloadedNone == 0 || stats.DownloadedUnknown == 0 || len(stats.RecentDownloads) == 0 {
		t.Errorf("the library lacks variety: %+v", stats)
	}
	settings, err := config.Load(config.DefaultPath)
	if err != nil {
		t.Fatal(err)
	}
	folder, err := config.AbsolutePath(megaFolder)
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{settings.MegaGet, settings.MegaWhoami, settings.MegaLogin, settings.MegaLogout} {
		if resolved, err := config.AbsolutePath(command); err != nil || filepath.Dir(resolved) != folder {
			t.Errorf("the demo would run %s (%v)", command, err)
		}
	}
}
