//go:build unix

package mega

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yexca/recordtree/internal/domain"
)

func TestExitCodeOfAKilledCommandIsItsSignal(t *testing.T) {
	result := must[domain.MegaCommandResult](t)(run(t.Context(), invocation{executable: "sh", arguments: []string{"-c", "kill -TERM $$"}}))
	equal(t, "exit code", result.ExitCode, int64(-15))
}

func TestFileWithoutPermissionToRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mega-get")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result := must[domain.MegaCommandResult](t)(Get(t.Context(), path, testLink, t.TempDir(), nil))
	equal(t, "exit code", result.ExitCode, int64(1))
}

// Only Windows gives batch files to a shell, which would read the characters of a link.
func TestBatchFileNamesMeanNothingOutsideWindows(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "mega-get.bat")
	if err := os.WriteFile(filepath.Join(directory, "MEGAclient.exe"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	const link = testLink + "%PATH%&#<key>"
	result := must[domain.MegaCommandResult](t)(Get(t.Context(), path, link, directory, nil))
	equal(t, "result", result, domain.MegaCommandResult{Stdout: "--\n" + link + "\n" + directory + "\n"})
}
