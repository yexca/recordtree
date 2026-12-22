package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yexca/recordtree/internal/app"
	"github.com/yexca/recordtree/internal/app/apptest"
	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/mega/megatest"
)

func TestMain(m *testing.M) { megatest.Main(m) }

// run is one start of the program.
type run struct {
	code           int
	stdout, stderr string
}

// start runs the program in the working directory. It has no file picker.
func start(t testing.TB, input string, arguments ...string) run {
	t.Helper()
	return startWithPicker(t, func(context.Context) (string, error) { return "", errNoPicker }, input, arguments...)
}

func startWithPicker(t testing.TB, pick func(context.Context) (string, error), input string, arguments ...string) run {
	t.Helper()
	var stdout, stderr strings.Builder
	program := Program{Stdin: strings.NewReader(input), Stdout: &stdout, Stderr: &stderr, pick: pick}
	code := program.Run(t.Context(), arguments)
	return run{code, stdout.String(), stderr.String()}
}

// setup creates an environment with the sample library.
func setup(t testing.TB) *apptest.Environment {
	t.Helper()
	return setupWith(t, apptest.Sample())
}

func setupWith(t testing.TB, records []apptest.Record) *apptest.Environment {
	t.Helper()
	e := apptest.Setup(t)
	if got := start(t, "", "import", e.WriteWorkbook("sample.xlsx", records)); got.code != 0 {
		t.Fatalf("import: %+v", got)
	}
	return e
}

func (r run) check(t testing.TB, code int, stdout, stderr string) {
	t.Helper()
	if r.code != code || !strings.Contains(r.stdout, stdout) || !strings.Contains(r.stderr, stderr) || stderr == "" && r.stderr != "" {
		t.Errorf("got exit code %d, stdout:\n%s\nstderr:\n%s\nwant %d with %q and %q", r.code, r.stdout, r.stderr, code, stdout, stderr)
	}
}

func equal(t testing.TB, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\ngot  %+v\nwant %+v", what, got, want)
	}
}

func TestWrongCommandLinesAreExplained(t *testing.T) {
	apptest.Setup(t)
	for line, want := range map[string]string{
		"bogus":                         "unknown command",
		"stats extra":                   "unknown command",
		"search-actor":                  "accepts 1 arg",
		"search-actor a b":              "accepts 1 arg",
		"search-actor a --bogus":        "unknown flag: --bogus",
		"search-actor a --limit x":      "it must be an integer",
		"actor-records x":               "it must be an integer",
		"download 1 --limit x":          "it must be an integer",
		"list-undownloaded --actor-id=": "it must be an integer",
		"search-title a -actor 1":       "unknown shorthand flag",
	} {
		t.Run(line, func(t *testing.T) { start(t, "", strings.Fields(line)...).check(t, 2, "", want) })
	}
	start(t, "").check(t, 2, "Available Commands:", "")
	start(t, "", "--help").check(t, 0, "Available Commands:", "")
}

func TestVersion(t *testing.T) {
	var out strings.Builder
	program := Program{Version: "1.2.3", Stdout: &out, Stderr: &out}
	// The release workflow compares this text with the tag.
	equal(t, "exit code", program.Run(t.Context(), []string{"--version"}), 0)
	equal(t, "output", out.String(), "recordtree version 1.2.3\n")
}

func TestExitCodesOfErrors(t *testing.T) {
	e := setup(t)
	for line, want := range map[string]struct {
		code    int
		message string
	}{
		"search-actor a --limit 0": {2, "Error: "},
		"search-date":              {2, "Error: search-date requires --from or --to."},
		"search-date --from x":     {2, "Error: "},
		"download":                 {2, "Error: download requires a record id or --actor."},
		"download 1 --actor 1":     {2, "Error: Use either a record id or --actor, not both."},
		"info 999":                 {3, "Error: Record not found: 999"},
		"actor-records 999":        {3, "Error: Actor not found: 999"},
		"import missing.xlsx":      {3, "missing.xlsx"},
		"serve --port 65536":       {2, "Error: The port must be from 0 to 65535."},
	} {
		t.Run(line, func(t *testing.T) { start(t, "", strings.Fields(line)...).check(t, want.code, "", want.message) })
	}
	text := filepath.Join(e.Dir, "notes.txt")
	if err := os.WriteFile(text, []byte("text"), 0o666); err != nil {
		t.Fatal(err)
	}
	start(t, "", "import", text).check(t, 2, "", "Unsupported import file extension")

	e.Configure(func(settings *config.Config) { settings.DatabasePath = filepath.Join(e.Dir, "missing.sqlite3") })
	start(t, "", "stats").check(t, 2, "", "Error: Database file does not exist: "+filepath.Join(e.Dir, "missing.sqlite3"))
}

func TestInitAndDoctor(t *testing.T) {
	e := apptest.Setup(t)
	for range 2 {
		start(t, "", "init").check(t, 0, "Schema     3\n", "")
	}
	start(t, "", "doctor").check(t, 0, "mega_login     pass    Account: test\n", "")
	e.Fake.SetScript(megatest.Script{Whoami: megatest.Reply{Stderr: "Not logged in.\n", Exit: 57}})
	start(t, "", "doctor").check(t, 4, "mega_login     fail    MEGA is not logged in.", "")
}

func TestSearchCommandsAndTheirAliases(t *testing.T) {
	setup(t)
	id := regexp.MustCompile(`(?m)^\d+`)
	for line, want := range map[string][]string{
		"search-actor A":                             {"3", "1"},
		"search-title asmr":                          {"1"},
		"search-source NICO --limit 1":               {"3"},
		"search-date --from 2026-01-01 --to=2026-01": nil,
		"search-date --to 2026-01-02":                {"1", "4"},
		"actor-records 2":                            {"2", "4"},
		"actor-records --limit 1_0.0 2":              {"2", "4"},
		"list-undownloaded --limit 2":                {"3", "2"},
		"list-undownload --actor-id 2":               {"2", "4"},
		"list-undownloaded --actor alpha":            {"3"},
		"list-undownloaded --source ツイキャス":           {"2"},
	} {
		t.Run(line, func(t *testing.T) {
			equal(t, "ids", id.FindAllString(start(t, "", strings.Fields(line)...).stdout, -1), want)
		})
	}
	start(t, "", "search-actor", "api").check(t, 0, "API Actor", "")
	start(t, "", "info", "4").check(t, 0, "source         -\n", "")
	start(t, "", "stats").check(t, 0, "Active links               8\n", "")
}

func TestTablesAlignWideCharacters(t *testing.T) {
	setup(t)
	want := `Undownloaded records
id  delivery_date  actor       title                      source      size     active_links  downloaded
--  -------------  ----------  -------------------------  ----------  -------  ------------  ----------
3   2026-02-01     alpha       Beta [draft] title         niconico    2.00 GB  2             none
2   2026-01-05     夜空みらい  図書館の静かな夜 ［前編］  ツイキャス  2.00 GB  1             none
1   2026-01-02     API Actor   API ASMR title             niconico    2.00 GB  3             none
4   2025-12-31     夜空みらい  年末の雑談                 -           2.00 GB  2             none
`
	if got := start(t, "", "list-undownloaded").stdout; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestLongTextContinuesOnTheNextLine(t *testing.T) {
	lines := [][]string{{"id", "title", "path"}, {"1", "図書館の静かな夜", "C:/a/long/path/file.txt"}, {"2", "short", "x"}}
	widths := columnWidths(lines, 30)
	equal(t, "widths", widths, []int{2, 12, 12})
	var text strings.Builder
	for _, line := range lines {
		writeRow(&text, line, widths)
	}
	want := `id  title         path
1   図書館の静か  C:/a/long/pa
    な夜          th/file.txt
2   short         x
`
	if text.String() != want {
		t.Errorf("got\n%s\nwant\n%s", text.String(), want)
	}
}

func TestTableNeutralizesControlCharacters(t *testing.T) {
	var out strings.Builder
	program := Program{Stdout: &out}
	if err := program.table("T", []string{"a", "b"}, [][]string{{"x\x1b[31m", "one\r\ntwo"}}); err != nil {
		t.Fatal(err)
	}
	equal(t, "table", out.String(), "T\na       b\n------  --------\nx [31m  one  two\n")
}

func TestImportAsksForAMissingPath(t *testing.T) {
	e := apptest.Setup(t)
	path := e.WriteWorkbook("my export.xlsx", apptest.Sample())
	start(t, "\n\n \""+path+"\" \n", "import").check(t, 0, "Total rows         4\n", "")
	got := start(t, "", "import")
	got.check(t, 1, "Full path of the file to import: ", "Aborted.")
	start(t, "  \n", "import").check(t, 2, "", "Error: No import file selected.")

	picked := func(path string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return path, nil }
	}
	startWithPicker(t, picked(path), "", "import").check(t, 0, "Unchanged groups   4\n", "")
	startWithPicker(t, picked(""), "", "import").check(t, 2, "", "Error: No import file selected.")
}

func TestPickerStaysClosedWithoutADesktop(t *testing.T) {
	t.Setenv("SSH_CONNECTION", "192.0.2.1 50000 192.0.2.2 22")
	if _, err := openPicker(t.Context()); err != errNoPicker {
		t.Errorf("got error %v, want %v", err, errNoPicker)
	}
}

func TestImportAsksBeforeALargeRemoval(t *testing.T) {
	const refusal = "Error: The workbook leaves out 1 of the 4 records in the library, so nothing was imported."
	e := setup(t)
	path := e.WriteWorkbook("shorter.xlsx", apptest.Sample()[1:])
	start(t, "no\n", "import", path).check(t, 10, "allow the removal? [y/N]: ", refusal)
	start(t, "", "import", path).check(t, 10, "", "Use --allow-removal")
	start(t, "", "info", "1").check(t, 0, "API ASMR title", "")
	start(t, "y\n", "import", path).check(t, 0, "Removed groups     1\n", refusal)

	start(t, "", "import", e.WriteWorkbook("sample.xlsx", apptest.Sample())).check(t, 0, "Status             completed\n", "")
	start(t, "", "import", path, "--allow-removal").check(t, 0, "Removed groups     1\n", "")
}

func TestImportShowsProgressOnlyInATerminal(t *testing.T) {
	t.Parallel()
	total := int64(200)
	for width, want := range map[int]string{
		0:  "",
		80: "\rReading 50/200 (25%)\rReading 50/200 (25%)\rWriting             \rWriting\r       \r",
	} {
		var out strings.Builder
		line := progressLine{out: &out, width: width}
		line.show(domain.ImportProgress{Phase: "Reading", CompletedRows: 50, TotalRows: &total})
		line.show(domain.ImportProgress{Phase: "Writing"})
		line.clear()
		equal(t, "output", out.String(), want)
	}
}

func history(t testing.TB) (statuses []string) {
	t.Helper()
	service := app.New()
	defer service.Close()
	page, err := service.ListDownloads(t.Context(), app.DownloadFilter{}, 1, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, download := range page.Items {
		statuses = append(statuses, download.Status)
	}
	return statuses
}

func TestDownloadAsksFirst(t *testing.T) {
	e := setup(t)
	e.Script(map[string]megatest.Reply{apptest.Link(1): {Stdout: "100%\n"}})

	got := start(t, "", "download", "1")
	got.check(t, 1, "Continue with download? [y/N]: ", "Aborted.")
	equal(t, "history without an answer", history(t), []string(nil))

	got = start(t, "\n", "download", "1")
	got.check(t, 0, "Status        cancelled\n", "")
	if !strings.Contains(got.stdout, "Types          .m4a, .mp4\n") || !strings.Contains(got.stdout, "Exclude .par2  yes\n") {
		t.Errorf("got the plan\n%s", got.stdout)
	}
	equal(t, "links after no", e.Fake.Links(), []string(nil))

	start(t, "what\nYES\n", "download", "1", "--types", "mp4").check(t, 0, "100%\nDownload summary\n", "")
	equal(t, "links after yes", e.Fake.Links(), []string{apptest.Link(1)})
	equal(t, "history", history(t), []string{"completed", "cancelled"})
}

func TestDownloadExitCodes(t *testing.T) {
	e := setup(t)
	folder := filepath.Join(e.Dir, "chosen")
	start(t, "", "download", "1", "--yes", "--include-par2", "--output", folder).check(t, 0, folder, "")
	equal(t, "links", e.Fake.Links(), []string{apptest.Link(1), apptest.Link(2), apptest.Link(3)})

	// The three spellings of --actor and both names of --count.
	for i, arguments := range [][]string{{"-actor", "2", "--limit", "1"}, {"-actor=2", "--count=1"}, {"--actor", "2"}} {
		got := start(t, "", slices.Concat([]string{"download", "--yes"}, arguments)...)
		if i < 2 {
			got.check(t, 0, "Actor download summary", "")
		} else {
			got.check(t, 0, "No undownloaded records found for actor id 2.", "")
		}
	}

	e.Script(map[string]megatest.Reply{apptest.Link(5): {Exit: 9}})
	start(t, "", "download", "3", "--yes").check(t, 10, "Failed        1\n", "")
	start(t, "", "download", "--actor", "3", "--yes").check(t, 10, "failed", "")
	e.Fake.SetScript(megatest.Script{Whoami: megatest.Reply{Stderr: "Not logged in.\n", Exit: 57}})
	start(t, "", "download", "3", "--yes").check(t, 5, "Status        blocked\n", "")
	start(t, "", "download", "--actor", "3", "--yes").check(t, 5, "blocked", "")
}

func TestActorDownloadTakesThreeRecordsByDefault(t *testing.T) {
	e := setupWith(t, apptest.Larger())
	service := app.New()
	defer service.Close()
	actors, err := service.SearchActors(t.Context(), "Other", 1)
	if err != nil || len(actors) != 1 {
		t.Fatal(actors, err)
	}
	start(t, "", "download", "--actor", fmt.Sprint(actors[0].ID), "--yes").check(t, 0, "Actor download summary", "")
	equal(t, "number of downloads", len(e.Fake.Links()), 3)
}

func TestCtrlCInterruptsADownload(t *testing.T) {
	e := setup(t)
	gate := megatest.NewGate(t)
	e.Script(map[string]megatest.Reply{apptest.Link(4): {Gate: gate.Address(), Hold: true}})
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	var stdout, stderr strings.Builder
	program := Program{Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr}
	ended := make(chan int, 1)
	go func() { ended <- program.Run(ctx, []string{"download", "2", "--yes"}) }()
	command := gate.Arrive()
	interrupt()
	equal(t, "exit code", <-ended, exitInterrupted)
	if !command.Ends(15 * time.Second) {
		t.Error("MEGAcmd still runs")
	}
	equal(t, "history", history(t), []string{"interrupted"})
}

// A prompt cannot stop reading, but the program has to end.
func TestCtrlCLeavesAPrompt(t *testing.T) {
	setup(t)
	input, writer := io.Pipe()
	defer writer.Close()
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	program := Program{Stdin: input, Stdout: interruptAt{"[y/N]: ", interrupt}, Stderr: io.Discard}
	equal(t, "exit code", program.Run(ctx, []string{"download", "1"}), exitInterrupted)
	equal(t, "history", history(t), []string(nil))
}

// interruptAt is an output that interrupts the program after a text.
type interruptAt struct {
	text      string
	interrupt func()
}

func (w interruptAt) Write(data []byte) (int, error) {
	if strings.HasSuffix(string(data), w.text) {
		w.interrupt()
	}
	return len(data), nil
}

func TestServeAnswersUntilCtrlC(t *testing.T) {
	apptest.Setup(t)
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	output, writer := io.Pipe()
	program := Program{Stdin: strings.NewReader(""), Stdout: writer, Stderr: io.Discard}
	ended := make(chan int, 1)
	go func() { ended <- program.Run(ctx, []string{"serve", "--port", "0"}) }()
	line := make([]byte, 200)
	n, err := output.Read(line)
	if err != nil {
		t.Fatal(err)
	}
	_, url, _ := strings.Cut(string(line[:n]), " on ")
	url, _, _ = strings.Cut(url, " ")
	response, err := http.Get(url + "/api/stats")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	equal(t, "status with the new library", response.StatusCode, http.StatusOK)
	http.DefaultClient.CloseIdleConnections()
	interrupt()
	equal(t, "exit code", <-ended, 0)
}
