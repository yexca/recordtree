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
