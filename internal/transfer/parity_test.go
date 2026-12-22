package transfer

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/jobs"
	"github.com/yexca/recordtree/internal/mega/megatest"
	"github.com/yexca/recordtree/internal/store"
)

// step is one action of a scenario. scripts/go_download_parity.py does the same.
type step struct {
	want    string          // Summary of the outcome.
	Action  string          `json:"action"`
	Request any             `json:"request"`
	Script  megatest.Script `json:"script"`
	Config  string          `json:"config"`
	Free    int64           `json:"free"`
}

type credentials struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	AuthCode string `json:"auth_code"`
}

// outcomes is what a scenario leaves apart from its rows.
type outcomes struct {
	Outcomes []any          `json:"outcomes"`
	History  map[string]any `json:"history"`
}

func outcome(result any, err error) any {
	if err != nil {
		return map[string]any{"error": strings.TrimPrefix(fmt.Sprintf("%T: %v", err, err), "*domain.")}
	}
	return map[string]any{"result": result}
}

// merged returns the arguments of a request as one JSON object.
func merged(request interface {
	Target() any
	Options() any
}) map[string]any {
	object := map[string]any{}
	for _, part := range []any{request.Target(), request.Options()} {
		data, err := json.Marshal(part)
		if err != nil {
			panic(err)
		}
		if err := json.Unmarshal(data, &object); err != nil {
			panic(err)
		}
	}
	return object
}

// TestDownloadsInBothImplementations runs the same scenario with Python and Go on copies of one
// library and compares the rows, results, logs, and jobs. `make go-parity` sets the variable to a
// Python command.
func TestDownloadsInBothImplementations(t *testing.T) {
	python := strings.Fields(os.Getenv("RECORDTREE_PYTHON"))
	if len(python) == 0 {
		t.Skip("RECORDTREE_PYTHON is not set")
	}
	e := setup(t)
	mega, err := os.ReadFile(filepath.Join("..", "..", "recordtree", "mega.py"))
	if err != nil {
		t.Fatal(err)
	}
	// Python without its own checks passes such links to cmd.exe.
	special := bytes.Contains(mega, []byte("double quote"))

	second, secondLinks := e.addRecord("Batch Actor", "図書 “Ünïcode” title", domain.LinkItem{MegaURL: url("second"), FileType: new(".zip"), SizeBytes: 10})
	e.addRecord("Batch Actor", "Third: a/b?", domain.LinkItem{MegaURL: url("third"), FileType: new(".zip"), SizeBytes: 20},
		domain.LinkItem{MegaURL: url("third-b"), SizeBytes: 5})
	e.addRecord("Batch Actor", "Fourth", domain.LinkItem{MegaURL: url("fourth"), FileType: new(".zip"), SizeBytes: 30})
	unsafe, _ := e.addRecord("Unsafe Actor", "Unsafe links",
		domain.LinkItem{MegaURL: url("a&b%PATH%^c|d<e>f!g"), FileType: new(".zip"), SizeBytes: 1},
		domain.LinkItem{MegaURL: url(`quote"&whoami`), FileType: new(".zip"), SizeBytes: 1})
	found, err := e.db.GetRecord(t.Context(), fmt.Sprint(second))
	if err != nil {
		t.Fatal(err)
	}
	batchActor := e.actorID("Batch Actor")
	// The process of the first download ended while it ran.
	e.write(func(ctx context.Context, tx *store.Tx) error {
		request, err := formatRequest(Request{Record: found.SourceKey}, "")
		if err != nil {
			return err
		}
		request = strings.Replace(request, `"output": ""`, `"output": null`, 1)
		id, err := tx.CreateDownload(ctx, store.NewDownload{RecordGroupID: second, Status: "running", RequestJSON: &request})
		if err != nil {
			return err
		}
		item, err := tx.CreateDownloadItem(ctx, id, secondLinks[0])
		if err != nil {
			return err
		}
		return tx.StartDownloadItem(ctx, item)
	})

	// Python works in a folder of its own with a copy of the library.
	pythonDir, err := config.AbsolutePath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	queryRows(t, e.settings.DatabasePath, "VACUUM INTO ?", filepath.Join(pythonDir, "library.sqlite3"))

	steps := func(dir string) []step {
		if err := os.MkdirAll(filepath.Join(dir, "chosen folder"), 0o777); err != nil {
			t.Fatal(err)
		}
		loggedIn := megatest.Reply{Stdout: "Account e-mail: user@example.com\r\n"}
		working := megatest.Script{Whoami: loggedIn, Get: map[string]megatest.Reply{
			url(1): {Stdout: "one ✓\r\n10%\r50%\r100%\r\n"},
			url(2): {Stderr: "two: Ünïcode\n"},
			url(3): {Raw: []byte("bad \xff\xe5\x9b byte\n")},
		}}
		var long strings.Builder // More than one message and one event can hold.
		for i := range 1000 {
			fmt.Fprintf(&long, "長い line %d\n", i)
		}
		failing := megatest.Script{Whoami: loggedIn, Get: map[string]megatest.Reply{
			url(1):       {Stdout: long.String(), Exit: 9},
			url(2):       {Exit: 57},
			url("third"): {Stderr: "Failed to find the link\r\n", Exit: 3},
		}}
		mixed := failing
		mixed.Get = map[string]megatest.Reply{url(1): working.Get[url(1)], url(2): {Stdout: "progress\n", Pause: true, Stderr: "  over quota \n", Exit: 5}}
		loggedOut := working
		loggedOut.Whoami = megatest.Reply{Stderr: "[err: 12:00:00] Not logged in.\n", Exit: 57}
		badLogin := working
		badLogin.Login = megatest.Reply{Stderr: "Login failed: invalid email or password\n", Exit: 9}
		badLogin.Logout = megatest.Reply{Exit: 4}

		settings := e.settings
		settings.DatabasePath = filepath.Join(dir, "library.sqlite3")
		settings.DownloadsDir = filepath.Join(dir, "files")
		settings.LogsDir = filepath.Join(dir, "logs")
		settings.CacheDir = filepath.Join(dir, "temporary")
		text := func(change func(*config.Config)) string {
			changed := settings
			change(&changed)
			path := filepath.Join(dir, "config", "config.toml")
			if _, err := config.Save(path, changed); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			return string(data)
		}
		normal := text(func(*config.Config) {})
		noGet := text(func(c *config.Config) { c.MegaGet = e.fake.Command("missing-get") })
		noWhoami := text(func(c *config.Config) { c.MegaWhoami = e.fake.Command("missing-whoami") })
		withPar2 := text(func(c *config.Config) {
			c.IncludePar2ByDefault, c.SafetyMarginPercent, c.SafetyMarginMinMB = true, 50, 0
		})

		const plenty = 1 << 40
		record, chosen := Request{Record: e.record}, []int64{e.links[2], e.links[0]}
		folder := filepath.Join(dir, "chosen folder")
		steps := []step{
			{"1", "recover", nil, working, normal, plenty},
			{"0", "recover", nil, working, normal, plenty},
			{"completed", "resume", int64(1), working, normal, plenty},
			{"failed", "download", record, mixed, normal, plenty},
			{"completed", "resume", int64(3), working, normal, plenty},
			{"completed", "resume", int64(4), working, normal, plenty},
			{"failed", "download", record, failing, normal, plenty},
			{"blocked", "download", record, loggedOut, normal, plenty},
			{"blocked", "download", record, working, noGet, plenty},
			{"blocked", "download", record, working, noWhoami, plenty},
			{"blocked", "download", record, working, normal, 1 << 30},
			{"blocked", "download", record, working, withPar2, 899},
			{"completed", "download", record, working, withPar2, 900},
			{"cancelled", "decline", record, working, normal, plenty},
			{"completed", "download", Request{Record: e.record, LinkIDs: chosen}, working, normal, plenty},
			{"completed", "resume", int64(13), working, normal, plenty},
			{"failed", "download", Request{Record: e.record, LinkIDs: chosen, Output: folder}, failing, normal, plenty},
			{"completed", "resume", int64(14), working, normal, plenty},
			{"ValidationError: Not active links of record 1: 999", "download", Request{Record: e.record, LinkIDs: []int64{e.links[0], 999}}, working, normal, plenty},
			{"ValidationError: No links selected.", "download", Request{Record: e.record, LinkIDs: []int64{}}, working, normal, plenty},
			{"NotFoundError: Record not found: 999", "download", Request{Record: "999"}, working, normal, plenty},
			{"completed", "download", Request{Record: e.record, Types: new("M4A, .par2"), IncludePar2: true}, working, normal, plenty},
			{"ValidationError: No links selected after excluding .par2 and applying --types .doc.", "download", Request{Record: e.record, Types: new("doc")}, working, normal, plenty},
			{"completed", "download", Request{Record: e.record, Output: filepath.Join(dir, "absent", "x")}, working, normal, plenty},
			{"failed: Download ended with status: failed", "job", record, mixed, normal, plenty},
			{"completed", "job", Request{Record: e.record, Types: new("mp4"), Output: folder}, working, normal, plenty},
			{"failed: Download ended with status: failed", "job", record, failing, normal, plenty},
			{"failed: MEGA is not logged in. Use Settings or run mega-login.", "job", record, loggedOut, normal, plenty},
			{"failed: Record not found: 999", "job", Request{Record: "999"}, working, normal, plenty},
			{"failed: Download ended with status: failed", "actor job", ActorRequest{ActorID: batchActor, Count: 3}, failing, normal, plenty},
			{"failed: Download ended with status: failed", "actor job", ActorRequest{ActorID: batchActor, Count: 3, Output: folder}, loggedOut, normal, plenty},
			{"completed", "actor job", ActorRequest{ActorID: batchActor, Count: 1}, working, normal, plenty},
			{"completed", "actor job", ActorRequest{ActorID: batchActor, Count: 1}, working, normal, plenty},
			{"failed: Actor not found: 999", "actor job", ActorRequest{ActorID: 999, Count: 1}, working, normal, plenty},
			{"logged in: true", "account", nil, working, normal, plenty},
			{"logged in: false", "account", nil, loggedOut, noGet, plenty},
			{"logged in: false", "account", nil, working, noWhoami, plenty},
			{"logged in: true", "login", credentials{Email: "user@example.com", Password: "synthetic"}, working, normal, plenty},
			{"ExternalToolError: Login failed: invalid email or password", "login", credentials{Email: "user@example.com", Password: "synthetic"}, badLogin, normal, plenty},
			{"ValidationError: MEGA email is required.", "login", credentials{Email: " ", Password: "synthetic"}, working, normal, plenty},
			{"logged in: true", "logout", nil, working, normal, plenty},
			{"ExternalToolError: mega-logout failed with exit code 4.", "logout", nil, badLogin, normal, plenty},
		}
		if special {
			steps = append(steps, step{"failed", "download", Request{Record: fmt.Sprint(unsafe)}, working, normal, plenty})
		}
		return steps
	}

	runPython := func(dir string, steps []step) (result outcomes) {
		t.Helper()
		data, err := json.Marshal(map[string]any{
			"directory": dir, "script_file": filepath.Join(e.fake.Dir, "script.json"), "steps": pythonSteps(steps),
		})
		if err != nil {
			t.Fatal(err)
		}
		scenario := filepath.Join(t.TempDir(), "scenario.json")
		if err := os.WriteFile(scenario, data, 0o666); err != nil {
			t.Fatal(err)
		}
		command := exec.CommandContext(t.Context(), python[0], append(python[1:],
			filepath.Join("..", "..", "scripts", "go_download_parity.py"), scenario)...)
		var stderr bytes.Buffer
		command.Stderr = &stderr
		output, err := command.Output()
		if err != nil {
			t.Fatalf("%v\n%s", err, stderr.Bytes())
		}
		if err := json.Unmarshal(output, &result); err != nil {
			t.Fatalf("%v: %s", err, output)
		}
		return result
	}

	want := runPython(pythonDir, steps(pythonDir))
	wantCalls := e.fake.Calls()
	service := New(e.db, filepath.Join(e.dir, "config", "config.toml"), e.disk)
	var got outcomes
	goSteps := steps(e.dir)
	for _, step := range goSteps {
		if err := os.WriteFile(service.configPath, []byte(step.Config), 0o666); err != nil {
			t.Fatal(err)
		}
		e.fake.SetScript(step.Script)
		*e.disk = fakeDisk(step.Free)
		got.Outcomes = append(got.Outcomes, outcome(act(t, service, step)))
	}
	compare(t, "calls", normalize(t, sharedCalls(e.fake.Calls()), e.dir), normalize(t, wantCalls, pythonDir))
	got.History = history(t, service)

	for i, step := range goSteps {
		equal(t, fmt.Sprintf("summary of step %d", i), summary(got.Outcomes[i]), step.want)
		compare(t, fmt.Sprintf("outcome of step %d, %s %+v", i, step.Action, step.Request),
			normalize(t, got.Outcomes[i], e.dir), normalize(t, want.Outcomes[i], pythonDir))
	}
	compare(t, "history", normalize(t, got.History, e.dir), normalize(t, want.History, pythonDir))
	pythonPath := filepath.Join(pythonDir, "library.sqlite3")
	for _, table := range []string{"downloads", "download_items", "download_links", "record_groups"} {
		statement := "SELECT * FROM " + table + " ORDER BY id"
		gotRows, wantRows := queryRows(t, e.settings.DatabasePath, statement), queryRows(t, pythonPath, statement)
		if len(gotRows) != len(wantRows) || len(gotRows) == 0 {
			t.Fatalf("%s: got %d rows, want %d", table, len(gotRows), len(wantRows))
		}
		for i := range gotRows {
			compare(t, table, normalize(t, gotRows[i], e.dir), normalize(t, wantRows[i], pythonDir))
		}
		t.Logf("compared %d rows of %s", len(gotRows), table)
	}

	// Each implementation reads the downloads of the other one.
	compare(t, "history of Go in Python", normalize(t, runPython(e.dir, nil).History, e.dir), normalize(t, want.History, pythonDir))
	pythonLibrary, err := store.Open(t.Context(), pythonPath)
	if err != nil {
		t.Fatal(err)
	}
	defer pythonLibrary.Close()
	crossed := New(pythonLibrary, filepath.Join(pythonDir, "config", "config.toml"), e.disk)
	compare(t, "history of Python in Go", normalize(t, history(t, crossed), pythonDir), normalize(t, want.History, pythonDir))
	request, err := crossed.ResumeRequest(t.Context(), 20) // A failed job.
	if err != nil {
		t.Fatal(err)
	}
	e.script(nil)
	*e.disk = 1 << 40
	result, err := crossed.Download(t.Context(), request, Hooks{})
	if err != nil || result.Status != "completed" || result.Completed != 2 {
		t.Errorf("resume a download of Python: %+v, %v", result, err)
	}
}

// sharedCalls returns the calls of Go without what Python does not do: it neither ends the options
// with "--" nor gives each link a folder of its own.
func sharedCalls(calls [][]string) [][]string {
	for i, call := range calls {
		call = slices.DeleteFunc(call, func(argument string) bool { return argument == "--" })
		if last := len(call) - 1; call[0] == "get" && strings.HasPrefix(filepath.Base(call[last]), folderPrefix) {
			call[last] = filepath.Dir(call[last])
		}
		calls[i] = call
	}
	return calls
}

// pythonSteps returns the steps with requests as keyword arguments.
func pythonSteps(steps []step) []step {
	converted := append([]step{}, steps...)
	for i := range converted {
		if request, ok := converted[i].Request.(interface {
			Target() any
			Options() any
		}); ok {
			converted[i].Request = merged(request)
		}
	}
	return converted
}

func act(t testing.TB, service *Service, step step) (any, error) {
	ctx := t.Context()
	hooks := Hooks{Confirm: func(*domain.DownloadPlan) bool { return step.Action != "decline" }}
	switch step.Action {
	case "download", "decline":
		return service.Download(ctx, step.Request.(Request), hooks)
	case "resume":
		request, err := service.ResumeRequest(ctx, step.Request.(int64))
		if err != nil {
			return nil, err
		}
		return service.Download(ctx, request, hooks)
	case "recover":
		return service.MarkInterrupted(ctx)
	case "account":
		return service.AccountStatus(ctx)
	case "login":
		login := step.Request.(credentials)
		return service.Login(ctx, login.Email, login.Password, login.AuthCode)
	case "logout":
		return service.Logout(ctx)
	}

	manager, err := jobs.New(1)
	if err != nil {
		return nil, err
	}
	var job jobs.Job
	switch request := step.Request.(type) {
	case Request:
		job, err = manager.StartDownload(request.Target(), request.Options(), func(ctx context.Context, output func(string)) (domain.DownloadExecutionResult, error) {
			return service.Download(ctx, request, Hooks{Output: output})
		})
	case ActorRequest:
		job, err = manager.StartActorDownload(request.Target(), request.Options(), func(ctx context.Context, output func(string)) (domain.ActorDownloadResult, error) {
			return service.DownloadActor(ctx, request, Hooks{Output: output})
		})
	}
	if err != nil {
		return nil, err
	}
	if err := manager.Subscribe(ctx, job.ID, jobs.Subscription{Send: func([]jobs.Event) error { return nil }}); err != nil {
		return nil, err
	}
	return manager.Get(job.ID)
}

// history returns the resume request and the log of every download.
func history(t testing.TB, service *Service) map[string]any {
	t.Helper()
	result := map[string]any{}
	for id := int64(1); ; id++ {
		if _, err := service.db.GetDownload(t.Context(), id); err != nil {
			return result
		}
		var resume any
		request, err := service.ResumeRequest(t.Context(), id)
		if err == nil {
			resume = merged(request)
		}
		log, logErr := service.Log(t.Context(), id)
		result[fmt.Sprint(id)] = map[string]any{"resume": outcome(resume, err), "log": outcome(log, logErr)}
	}
}

func (e *environment) actorID(name string) int64 {
	e.t.Helper()
	rows := queryRows(e.t, e.settings.DatabasePath, "SELECT id FROM actors WHERE name = ?", name)
	return rows[0]["id"].(int64)
}

// queryRows runs one statement on a database file and returns its rows.
func queryRows(t testing.TB, path, statement string, arguments ...any) []map[string]any {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.QueryContext(t.Context(), statement, arguments...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var result []map[string]any
	for rows.Next() {
		values, targets := make([]any, len(columns)), make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(targets...); err != nil {
			t.Fatal(err)
		}
		row := map[string]any{}
		for i, column := range columns {
			row[column] = values[i]
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

// jsonText returns the inside of a JSON string.
func jsonText(text string) string {
	data, err := json.Marshal(text)
	if err != nil {
		panic(err)
	}
	return strings.Trim(string(data), `"`)
}

var (
	timestamp = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|\+00:00)`)
	jobID     = regexp.MustCompile(`"id":"[0-9a-f]{32}"`)
)

// normalize returns a value as indented JSON without what differs between two runs: the folder,
// times, job ids, the case of the extension of a found program, and how output is split into
// events.
func normalize(t testing.TB, value any, dir string) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for range 3 { // The JSON of a request is a JSON string itself.
		dir = jsonText(dir)
		text = strings.ReplaceAll(text, dir, "<folder>")
	}
	text = timestamp.ReplaceAllString(text, "<time$2>")
	text = jobID.ReplaceAllString(text, `"id":"<job>"`)
	text = strings.ReplaceAll(text, `.BAT"`, `.bat"`)
	var decoded any
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		t.Fatal(err)
	}
	joinOutput(decoded)
	indented, err := json.Marshal(decoded, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		t.Fatal(err)
	}
	return string(indented)
}

// joinOutput joins consecutive output events of a job.
func joinOutput(outcome any) {
	object, _ := outcome.(map[string]any)
	job, _ := object["result"].(map[string]any)
	events, _ := job["events"].([]any)
	if events == nil {
		return
	}
	var joined []any
	for _, item := range events {
		event := item.(map[string]any)
		if len(joined) > 0 && event["type"] == "output" {
			if last := joined[len(joined)-1].(map[string]any); last["type"] == "output" {
				data := last["data"].(map[string]any)
				data["chunk"] = data["chunk"].(string) + event["data"].(map[string]any)["chunk"].(string)
				continue
			}
		}
		event["index"] = len(joined) + 1
		joined = append(joined, event)
	}
	job["events"] = joined
}

func compare(t testing.TB, what, got, want string) {
	t.Helper()
	if got == want {
		return
	}
	gotLines, wantLines := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := range min(len(gotLines), len(wantLines)) {
		if gotLines[i] != wantLines[i] {
			t.Errorf("%s, line %d:\ngot  %.600s\nwant %.600s", what, i+1, gotLines[i], wantLines[i])
			return
		}
	}
	t.Errorf("%s: got %d lines, want %d", what, len(gotLines), len(wantLines))
}

// summary returns the status that an outcome contains, or its error.
func summary(outcome any) string {
	data, err := json.Marshal(outcome)
	if err != nil {
		return err.Error()
	}
	var fields struct {
		Error  string `json:"error"`
		Result any    `json:"result"`
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err.Error()
	}
	if fields.Error != "" {
		return strings.TrimSpace(fields.Error)
	}
	object, ok := fields.Result.(map[string]any)
	if !ok {
		return fmt.Sprint(fields.Result)
	}
	if message, _ := object["error"].(string); message != "" {
		return fmt.Sprint(object["status"], ": ", message)
	}
	if login, ok := object["login"].(map[string]any); ok {
		return fmt.Sprint("logged in: ", login["logged_in"])
	}
	return fmt.Sprint(object["status"])
}
