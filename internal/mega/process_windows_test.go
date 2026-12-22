package mega

import (
	"os"
	"testing"

	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/mega/megatest"
)

// TestBatchFileNeverRunsPartOfALink uses a batch file that is not one of MEGAcmd's, so cmd.exe
// runs it. The link would create a file through the unprotected batch file.
func TestBatchFileNeverRunsPartOfALink(t *testing.T) {
	fake := megatest.Install(t)
	custom := fake.AddBatch("custom.cmd", "@echo off\r\n\"%~dp0MEGAclient.exe\" get %*\r\n")
	t.Chdir(t.TempDir()) // Where the link would create the file.
	const created = "created"
	for _, path := range []string{custom, custom + ". "} {
		_, err := Get(t.Context(), path, "https://example.invalid/file/secret&echo.>"+created, t.TempDir(), nil)
		wantError[*domain.ExternalToolError](t, err, "cmd.exe")
	}
	must[domain.MegaCommandResult](t)(Get(t.Context(), fake.Command("mega-get"), testLink+"&echo.>"+created, `C:\out`, nil))
	if _, err := os.Stat(created); err == nil {
		t.Error("a part of the link ran as a command")
	}
	equal(t, "calls", fake.Calls(), [][]string{{"get", "--", testLink + "&echo.>" + created, `C:\out`}})

	must[domain.MegaCommandResult](t)(Get(t.Context(), custom, "https://example.invalid/#!id!key", `C:\with space`, nil))
	equal(t, "calls", fake.Calls(), [][]string{{"get", "--", "https://example.invalid/#!id!key", `C:\with space`}})
}
