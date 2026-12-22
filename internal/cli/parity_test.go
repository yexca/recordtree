package cli

import (
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/yexca/recordtree/internal/app/apptest"
	"github.com/yexca/recordtree/internal/mega/megatest"
)

// commandLine is one start of the program with what the user types.
type commandLine struct {
	Args  []string `json:"args"`
	Input string   `json:"input"`
}

// TestCommandsInBothImplementations runs the same command lines with Python and Go on copies of one
// library and compares the exit codes and the words of the output. `make go-parity` sets the
// variable to a Python command.
func TestCommandsInBothImplementations(t *testing.T) {
	python := strings.Fields(os.Getenv("RECORDTREE_PYTHON"))
	if len(python) == 0 {
		t.Skip("RECORDTREE_PYTHON is not set")
	}
	repository, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	e := setupWith(t, apptest.Larger())
	e.Script(map[string]megatest.Reply{apptest.Link(1): {Stdout: "one ✓ 100%\n"}, apptest.Link(5): {Stderr: "broken\n", Exit: 9}})
	changed := e.WriteWorkbook("changed.xlsx", append(apptest.Larger()[1:], apptest.Record{
		Actor: "New actor", Date: "2026-03-01", Title: "New title", Source: "YouTube", FirstFile: 20, Files: []string{"mp4"},
	}))
	broken := filepath.Join(e.Dir, "notes.txt")
	if err := os.WriteFile(broken, []byte("text"), 0o666); err != nil {
		t.Fatal(err)
	}

	pythonDir := e.Copy()
	var commands []commandLine
	for _, line := range []string{
		"", "--help", "bogus", "stats extra", "init", "doctor", "stats",
		"search-actor", "search-actor a", "search-actor A --limit 1", "search-actor a --limit 0", "search-actor a --limit=x", "search-actor a --limit 1.0", "search-actor a b",
		"actor-records 2", "actor-records 2 --limit 1", "actor-records 99", "actor-records x", "actor-records -- -1", "actor-records",
		"search-title asmr", "search-title 図書館", "search-title x --limit -1", "search-source NICO", "search-source ツイ",
		"search-date", "search-date --from 2026-01-02", "search-date --to 2026-01-02 --limit 1", "search-date --from x", "search-date --from 2026-02-01 --to 2026-01-01",
		"list-undownloaded", "list-undownload --limit 2", "list-undownloaded --actor api", "list-undownloaded --actor-id 2", "list-undownloaded --actor-id x", "list-undownloaded --source nico",
		"info 1", "info 4", "info 99", "info x", "info",
		"download", "download 1 --actor 2", "download 1 -actor 2", "download 99 --yes", "download 1 --types zip --yes", "download 1 --limit x", "download 1 --bogus",
		"download 1 --yes --types mp4", "download 1 --yes", "download 1 --yes --include-par2 --output chosen", "download 3 --yes", "download 3 --yes --types .TXT,zip",
		"download -actor 3 --limit 1 --yes", "download --actor 2 --count 1 --yes", "download --actor 2 --yes --types mp4", "download --actor 99 --yes", "download --actor 2 --count 0 --yes",
		"import missing.xlsx", "import missing.txt", "import a b", "stats", "info 1", "list-undownloaded",
	} {
		commands = append(commands, commandLine{Args: strings.Fields(line)})
	}
	commands = append(commands,
		commandLine{Args: []string{"import", broken}}, commandLine{Args: []string{"import"}}, commandLine{Args: []string{"import"}, Input: "\n\n\"" + broken + "\"\n"},
		commandLine{Args: []string{"import"}, Input: "\n " + changed + " \n"}, commandLine{Args: []string{"import", changed}},
		commandLine{Args: []string{"stats"}}, commandLine{Args: []string{"info", "15"}},
		commandLine{Args: []string{"download", "2"}}, commandLine{Args: []string{"download", "2"}, Input: "\n"}, commandLine{Args: []string{"download", "2"}, Input: "No\n"},
		commandLine{Args: []string{"download", "2"}, Input: "Y\n"}, commandLine{Args: []string{"stats"}},
	)

	scenario, err := json.Marshal(map[string]any{"directory": pythonDir, "commands": commands})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "scenario.json")
	if err := os.WriteFile(path, scenario, 0o666); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(python[0], append(python[1:], filepath.Join(repository, "scripts", "go_app_parity.py"), "commands", path)...)
	command.Dir = repository // Where uv finds the project.
	var stderr strings.Builder
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		t.Fatalf("Python: %v\n%s", err, &stderr)
	}
	var results []struct {
		Code   int    `json:"code"`
		Stdout string `json:"stdout"`
		Stderr string `json:"stderr"`
	}
	if err := json.Unmarshal(output, &results); err != nil {
		t.Fatal(err)
	}

	for i, line := range commands {
		got, want := start(t, line.Input, line.Args...), results[i]
		name := strings.Join(line.Args, " ") + " " + strings.TrimSpace(line.Input)
		if got.code != want.Code {
			t.Errorf("%s: got exit code %d, Python has %d\n%s\n%s", name, got.code, want.Code, got.stderr, want.Stdout+want.Stderr)
			continue
		}
		if strings.Contains(want.Stdout+want.Stderr, "Usage:") {
			continue // The help and the explanations of a wrong command line are worded differently.
		}
		gotWords := words(prompt.ReplaceAllString(got.stdout, "")+got.stderr, e.Dir, pythonDir)
		wantWords := words(echoedPrompt.ReplaceAllString(want.Stdout, "")+want.Stderr, e.Dir, pythonDir)
		if gotWords != wantWords {
			t.Errorf("%s:\nGo:     %s\nPython: %s", name, gotWords, wantWords)
		}
	}
}

var (
	prompt = regexp.MustCompile(`Full path of the file to import: |Continue with download\? \[y/N\]: `)
	// The test runner of Python shows the input like a terminal.
	echoedPrompt = regexp.MustCompile(`(?:Full path of the file to import|Continue with download\? \[y/N\]): [^\n]*(?:\n|$)`)

	decoration = regexp.MustCompile(`(?m)^.* steps \d+:\d\d:\d\d *$|[│┃|+─━┏┳┓┡╇┩├┼┤└┴┘┌┬┐]|-{2,}|<[a-z]+>`)
	changing   = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|\+00:00)|(?i:\.bat)\b|Free [\d.]+ [KMGT]?B`)
)

// words returns the words of an output without the frames of tables and what differs between two
// runs.
func words(output string, dirs ...string) string {
	for _, dir := range dirs {
		output = strings.ReplaceAll(output, dir, "FOLDER")
	}
	output = decoration.ReplaceAllString(output, " ")
	// Python takes a word in brackets for formatting and leaves it out.
	output = strings.ReplaceAll(output, "[draft]", "")
	output = strings.Join(strings.Fields(output), " ")
	return changing.ReplaceAllString(output, "CHANGING")
}
