package config

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/golden"
)

// recordedConfig has the field names of the Python AppConfig. Its paths are relative.
type recordedConfig struct {
	DatabasePath           string `json:"database_path"`
	DownloadsDir           string `json:"downloads_dir"`
	LogsDir                string `json:"logs_dir"`
	CacheDir               string `json:"cache_dir"`
	SafetyMarginPercent    int64  `json:"safety_margin_percent"`
	SafetyMarginMinMB      int64  `json:"safety_margin_min_mb"`
	IncludePar2ByDefault   bool   `json:"include_par2_by_default"`
	MaxConcurrentDownloads int64  `json:"max_concurrent_downloads"`
	FolderTemplate         string `json:"folder_template"`
	MegaGet                string `json:"mega_get"`
	MegaWhoami             string `json:"mega_whoami"`
	MegaLogin              string `json:"mega_login"`
	MegaLogout             string `json:"mega_logout"`
}

func record(config Config) recordedConfig {
	return recordedConfig{
		DatabasePath: DisplayPath(config.DatabasePath), DownloadsDir: DisplayPath(config.DownloadsDir),
		LogsDir: DisplayPath(config.LogsDir), CacheDir: DisplayPath(config.CacheDir),
		SafetyMarginPercent: config.SafetyMarginPercent, SafetyMarginMinMB: config.SafetyMarginMinMB,
		IncludePar2ByDefault: config.IncludePar2ByDefault, MaxConcurrentDownloads: config.MaxConcurrentDownloads,
		FolderTemplate: config.FolderTemplate, MegaGet: config.MegaGet, MegaWhoami: config.MegaWhoami,
		MegaLogin: config.MegaLogin, MegaLogout: config.MegaLogout,
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o666); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestConfigMatchesPython(t *testing.T) {
	want := golden.Load[struct {
		DefaultText string                        `json:"default_text"`
		Load        []golden.Case[string]         `json:"load"`
		Save        []golden.Case[jsontext.Value] `json:"save"`
	}](t, "config.json")
	workingDir := t.TempDir()
	t.Chdir(workingDir)

	golden.Run(t, "Load", want.Load, func(text string) (recordedConfig, error) {
		write(t, "config.toml", text)
		config, err := Load("config.toml")
		return record(config), err
	})
	golden.Run(t, "Save", want.Save, func(changes jsontext.Value) (string, error) {
		changed := record(Default())
		if err := json.Unmarshal(changes, &changed); err != nil {
			t.Fatal(err)
		}
		_, err := Save("config.toml", Config{
			DatabasePath: filepath.Join(workingDir, changed.DatabasePath), DownloadsDir: filepath.Join(workingDir, changed.DownloadsDir),
			LogsDir: filepath.Join(workingDir, changed.LogsDir), CacheDir: filepath.Join(workingDir, changed.CacheDir),
			SafetyMarginPercent: changed.SafetyMarginPercent, SafetyMarginMinMB: changed.SafetyMarginMinMB,
			IncludePar2ByDefault: changed.IncludePar2ByDefault, MaxConcurrentDownloads: changed.MaxConcurrentDownloads,
			FolderTemplate: changed.FolderTemplate, MegaGet: changed.MegaGet, MegaWhoami: changed.MegaWhoami,
			MegaLogin: changed.MegaLogin, MegaLogout: changed.MegaLogout,
		})
		return read(t, "config.toml"), err
	})
	if _, err := Ensure("default.toml"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, "default.toml"); got != want.DefaultText {
		t.Errorf("default config: got\n%s\nwant\n%s", got, want.DefaultText)
	}
}

func TestEnsureCreatesTheFileOnce(t *testing.T) {
	directory := t.TempDir()
	t.Chdir(directory)
	path, err := Ensure(DefaultPath)
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(path) || DisplayPath(path) != DefaultPath {
		t.Errorf("Ensure returned %s", path)
	}
	config, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(filepath.Dir(path), "recordtree.sqlite3"); config.DatabasePath != want {
		t.Errorf("database path is %s, want %s", config.DatabasePath, want)
	}
	const custom = "[paths]\ndatabase = \"custom.sqlite3\"\n"
	write(t, path, custom)
	if _, err := Ensure(DefaultPath); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); got != custom {
		t.Errorf("Ensure rewrote the file as %q", got)
	}
}

func TestLoadReportsAMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.toml")
	_, err := Load(path)
	if _, ok := errors.AsType[*domain.ConfigError](err); !ok || !strings.HasSuffix(err.Error(), "does not exist: "+path) {
		t.Errorf("got %v", err)
	}
}

func TestSavedPathsAndControlCharactersLoadAgain(t *testing.T) {
	workingDir, outside := t.TempDir(), t.TempDir()
	t.Chdir(workingDir)
	saved := Default()
	saved.DatabasePath = filepath.Join(outside, "library.sqlite3")
	saved.DownloadsDir = filepath.Join(workingDir, "downloads")
	saved.LogsDir = filepath.Join(workingDir, "logs")
	saved.CacheDir = filepath.Join(workingDir, "cache")
	saved.FolderTemplate = "line\nbreak\ttab"
	saved.MegaGet = "C:\\tools\\\"mega get\".bat\x7f"
	path, err := Save("settings.toml", saved)
	if err != nil {
		t.Fatal(err)
	}
	if text := read(t, path); !strings.Contains(text, "downloads = \"downloads\"\n") {
		t.Errorf("a path below the working directory is not relative:\n%s", text)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.DatabasePath != saved.DatabasePath || record(loaded) != record(saved) {
		t.Errorf("got  %+v\nwant %+v", loaded, saved)
	}
}

func TestResolvePath(t *testing.T) {
	base, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	resolvedBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	absolute := filepath.Join(base, "custom.sqlite3")
	for path, want := range map[string]string{
		absolute:      absolute,
		"a/b":         filepath.Join(resolvedBase, "a", "b"),
		"./a/../b/":   filepath.Join(resolvedBase, "b"),
		"~/library":   filepath.Join(home, "library"),
		"~":           home,
		"~other/a":    filepath.Join(resolvedBase, "~other", "a"),
		"missing/~/c": filepath.Join(resolvedBase, "missing", "~", "c"),
	} {
		if got, err := ResolvePath(base, path); err != nil || got != want {
			t.Errorf("ResolvePath(%q) = %q, %v, want %q", path, got, err, want)
		}
	}
}

func TestResolvePathFollowsSymbolicLinks(t *testing.T) {
	base, target := t.TempDir(), t.TempDir()
	if err := os.Symlink(target, filepath.Join(base, "link")); err != nil {
		t.Skip("symbolic links are not available: ", err)
	}
	resolvedTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ResolvePath(base, "link/new/file"); err != nil || got != filepath.Join(resolvedTarget, "new", "file") {
		t.Errorf("got %q, %v", got, err)
	}
}
