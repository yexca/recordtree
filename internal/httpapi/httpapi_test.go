package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/yexca/recordtree/internal/app"
	"github.com/yexca/recordtree/internal/app/apptest"
	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/jobs"
	"github.com/yexca/recordtree/internal/mega/megatest"
)

func TestMain(m *testing.M) { megatest.Main(m) }

// api is a server with the sample library.
type api struct {
	*apptest.Environment
	t    testing.TB
	app  *app.App
	jobs *jobs.Manager
	url  string
}

func setup(t testing.TB) *api {
	t.Helper()
	return setupWith(t, apptest.Sample())
}

func setupWith(t testing.TB, records []apptest.Record) *api {
	t.Helper()
	e := apptest.Setup(t)
	service := app.New()
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := service.Import(t.Context(), e.WriteWorkbook("sample.xlsx", records), app.ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	manager, err := jobs.New(1)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(New(service, manager, nil))
	t.Cleanup(func() {
		if err := manager.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
		server.Close()
	})
	return &api{e, t, service, manager, server.URL}
}

// send sends a request and returns the answer with its body. body may be nil.
func (a *api) send(method, path string, header http.Header, body io.Reader) (*http.Response, []byte) {
	a.t.Helper()
	request, err := http.NewRequestWithContext(a.t.Context(), method, a.url+path, body)
	if err != nil {
		a.t.Fatal(err)
	}
	for name, values := range header {
		request.Header[name] = values
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		a.t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		a.t.Fatal(err)
	}
	return response, data
}

var jsonHeader = http.Header{"Content-Type": {"application/json"}}

// call sends a request with a JSON body, unless it is empty, and reads the answer, which must have
// the given status.
func call[T any](a *api, method, path, body string, status int) T {
	a.t.Helper()
	header := http.Header{}
	if body != "" {
		header = jsonHeader
	}
	response, data := a.send(method, path, header, strings.NewReader(body))
	if response.StatusCode != status {
		a.t.Fatalf("%s %s %s: got status %d, want %d: %s", method, path, body, response.StatusCode, status, data)
	}
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		a.t.Fatalf("%s %s: %v in %s", method, path, err, data)
	}
	return value
}

type object = map[string]any

// job waits for the end of the job that a request started.
func (a *api) job(start startedJob) object {
	a.t.Helper()
	// The stream ends after the last event.
	response, events := a.send("GET", "/api/jobs/"+start.JobID+"/events", nil, nil)
	if response.StatusCode != http.StatusOK {
		a.t.Fatalf("got status %d for the events: %s", response.StatusCode, events)
	}
	return call[object](a, "GET", "/api/jobs/"+start.JobID, "", http.StatusOK)
}

func (a *api) upload(fileName string, content []byte) (*http.Response, []byte) {
	a.t.Helper()
	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	part, err := writer.CreateFormFile("file", fileName)
	if err != nil {
		a.t.Fatal(err)
	}
	part.Write(content)
	writer.Close()
	return a.send("POST", "/api/imports", http.Header{"Content-Type": {writer.FormDataContentType()}}, &form)
}

func equal(t testing.TB, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\ngot  %+v\nwant %+v", what, got, want)
	}
}

func ids(records []domain.RecordSummary) []int64 {
	var list []int64
	for _, record := range records {
		list = append(list, record.ID)
	}
	return list
}

func TestQueryParametersReachTheLibrary(t *testing.T) {
	a := setup(t)
	page := func(query string) []int64 {
		return ids(call[domain.RecordPage](a, "GET", "/api/records?"+query, "", 200).Items)
	}
	for query, want := range map[string][]int64{
		"":                     {3, 2, 1, 4},
		"sort=id_asc":          {1, 2, 3, 4},
		"page=2&page_size=3":   {4},
		"record_id=2":          {2},
		"title=asmr":           {1},
		"actor=api":            {1},
		"actor_id=2":           {2, 4},
		"source=nico":          {3, 1},
		"date_from=2026-02-01": {3},
		"date_to=2025-12-31":   {4},
		"file_type=m4a":        {1, 4},
		"downloaded=all":       nil,
		"only_undownloaded=on": {3, 2, 1, 4},
		// The last value counts, and a semicolon does not separate parameters.
		"record_id=1&record_id=2":                        {2},
		"title=" + url.QueryEscape("図書館") + "&actor=a;b": nil,
		"title=" + url.QueryEscape("図書館"):                {2},
	} {
		equal(t, query, page(query), want)
	}
	equal(t, "counts", call[domain.RecordStatusCounts](a, "GET", "/api/records/status-counts?actor_id=2", "", 200),
		domain.RecordStatusCounts{Total: 2, None: 2, Pending: 2})
	equal(t, "undownloaded", ids(call[[]domain.RecordSummary](a, "GET", "/api/records/undownloaded?limit=1", "", 200)), []int64{3})
	equal(t, "dates", ids(call[[]domain.RecordSummary](a, "GET", "/api/records/search/date?from=2026-01-01&to=2026-01-31", "", 200)), []int64{2, 1})
	equal(t, "counts of actors", call[map[string]int](a, "GET", "/api/actors/undownloaded-counts?ids=1,%202,,", "", 200), map[string]int{"1": 1, "2": 2})
	equal(t, "status of the errors page", call[object](a, "GET", "/api/imports/1/errors", "", 200)["page_size"], 100.0)
}

func TestInvalidParametersAreExplained(t *testing.T) {
	a := setup(t)
	settings := func(limit string) string {
		return `{"download": {"folder_template": "{title}", "safety_margin_percent": 1, "minimum_free_space_mb": 1, ` +
			`"include_par2_by_default": false, "max_concurrent_downloads": ` + limit + `}}`
	}
	for _, test := range []struct{ method, path, body, detail string }{
		{"GET", "/api/records?page=x", "", "page must be an integer."},
		{"GET", "/api/records?page=", "", "page must be an integer."},
		{"GET", "/api/records?page=1.5&only_undownloaded=maybe", "", "page must be an integer. only_undownloaded must be true or false."},
		{"GET", "/api/actors/abc", "", "actor_id must be an integer."},
		{"GET", "/api/jobs?kind=other", "", `kind must be "import" or "download".`},
		{"GET", "/api/jobs/any/events?after=x", "", "after must be an integer."},
		{"POST", "/api/downloads", "", "The request must contain JSON with the content type application/json."},
		{"POST", "/api/downloads", `{"record_id_or_key"`, "The request does not contain valid JSON."},
		{"POST", "/api/downloads", `[]`, "The request body must be an object."},
		{"POST", "/api/downloads", `{}`, "record_id_or_key is required."},
		{"POST", "/api/downloads", `{"record_id_or_key": 1}`, "record_id_or_key must be text."},
		{"POST", "/api/downloads", `{"record_id_or_key": "1", "link_ids": ["x"]}`, "link_ids must be a list of integers."},
		{"POST", "/api/downloads", `{"record_id_or_key": "1", "include_par2": null}`, "include_par2 must be true or false."},
		{"PUT", "/api/settings", `{}`, "download is required."},
		{"PUT", "/api/settings", `{"download": 1}`, "download must be an object."},
		{"PUT", "/api/settings", settings("0"), "max_concurrent_downloads must be an integer from 1 to 8."},
		{"PUT", "/api/settings", settings("9"), "max_concurrent_downloads must be an integer from 1 to 8."},
		{"PUT", "/api/settings", settings("1.5"), "max_concurrent_downloads must be an integer from 1 to 8."},
		{"PUT", "/api/settings", settings("2.0"), "max_concurrent_downloads must be an integer from 1 to 8."},
		{"PUT", "/api/settings", settings("true"), "max_concurrent_downloads must be an integer from 1 to 8."},
		{"PUT", "/api/settings", settings(`"2"`), "max_concurrent_downloads must be an integer from 1 to 8."},
		{"PUT", "/api/settings", settings("null"), "max_concurrent_downloads must be an integer from 1 to 8."},
	} {
		equal(t, test.method+" "+test.path+" "+test.body, call[failure](a, test.method, test.path, test.body, 422),
			failure{test.detail, "RequestValidationError"})
	}
	if limit, err := a.app.DownloadConcurrency(); err != nil || limit != 2 {
		t.Errorf("got the limit %d, %v after refused settings", limit, err)
	}
}

func TestErrorsKeepTheirStatusAndName(t *testing.T) {
	a := setup(t)
	for _, test := range []struct {
		method, path string
		status       int
		name         string
	}{
		{"GET", "/api/actors?limit=0", 400, "ValidationError"},
		{"GET", "/api/records?page=0", 400, "ValidationError"},
		{"GET", "/api/records?sort=" + url.QueryEscape("rg.id; DROP TABLE"), 400, "ValidationError"},
		{"GET", "/api/records/search/date", 400, "ValidationError"},
		{"GET", "/api/actors/undownloaded-counts?ids=1,x", 400, "ValidationError"},
		{"GET", "/api/records/999", 404, "NotFoundError"},
		{"PUT", "/api/actors/999/favorite", 404, "NotFoundError"},
		{"GET", "/api/jobs/missing", 404, "NotFoundError"},
		{"GET", "/api/jobs/missing/events", 404, "NotFoundError"},
		{"GET", "/api/maintenance/backups/other.sqlite3", 400, "ValidationError"},
		{"GET", "/api/unknown", 404, ""},
		{"GET", "/", 404, ""},
		{"POST", "/api/stats", 405, ""},
		{"DELETE", "/api/settings", 405, ""},
	} {
		got := call[failure](a, test.method, test.path, "", test.status)
		if got.Error != test.name || got.Detail == "" {
			t.Errorf("%s %s: got %+v, want the error %q", test.method, test.path, got, test.name)
		}
	}
	response, _ := a.send("POST", "/api/settings", nil, nil)
	equal(t, "allowed methods", response.Header.Get("Allow"), "GET, PUT")

	a.Configure(func(settings *config.Config) { settings.DatabasePath = filepath.Join(a.Dir, "missing.sqlite3") })
	equal(t, "without a database", call[failure](a, "GET", "/api/stats", "", 400),
		failure{"Database file does not exist: " + filepath.Join(a.Dir, "missing.sqlite3"), "ConfigError"})
}

func TestFavoriteActorsCanComeFirst(t *testing.T) {
	a := setup(t)
	if actor := call[domain.ActorSummary](a, "PUT", "/api/actors/2/favorite", "", 200); !actor.IsFavorite {
		t.Errorf("got %+v", actor)
	}
	names := func(query string) (names []string) {
		for _, actor := range call[domain.ActorPage](a, "GET", "/api/actors/page?"+query, "", 200).Items {
			names = append(names, actor.Name)
		}
		return names
	}
	equal(t, "by name", names(""), []string{"alpha", "API Actor", "夜空みらい"})
	equal(t, "favorites first", names("favorites_first=true"), []string{"夜空みらい", "alpha", "API Actor"})
	equal(t, "only favorites", names("favorites_only=1"), []string{"夜空みらい"})
	if actor := call[domain.ActorSummary](a, "DELETE", "/api/actors/2/favorite", "", 200); actor.IsFavorite {
		t.Errorf("got %+v", actor)
	}
}

func TestPlanAcceptsTypesAsTextOrList(t *testing.T) {
	a := setup(t)
	for _, types := range []string{`"mp4, .M4A"`, `["mp4", "m4a"]`} {
		plan := call[domain.DownloadPlan](a, "POST", "/api/records/1/download-plan", `{"types": `+types+`, "output": "  "}`, 200)
		equal(t, types, plan.TypeFilter, domain.TypeFilter{".m4a", ".mp4"})
		equal(t, "links for "+types, len(plan.SelectedLinks), 2)
		equal(t, "folder for "+types, plan.OutputDir, filepath.Join(a.Dir, "downloads", "API Actor", "1"))
	}
	plan := call[domain.DownloadPlan](a, "POST", "/api/records/1/download-plan", `{"link_ids": [3, "1"], "types": null}`, 200)
	equal(t, "chosen links", len(plan.SelectedLinks), 2)
}

func TestImportUploadsAWorkbook(t *testing.T) {
	a := setup(t)
	workbook, err := os.ReadFile(a.WriteWorkbook("changed.xlsx", append(apptest.Sample(), apptest.Record{
		Actor: "New actor", Date: "2026-03-01", Title: "New title", FirstFile: 20, Files: []string{"mp4"},
	})))
	if err != nil {
		t.Fatal(err)
	}
	response, data := a.upload("../unsafe fixture.xlsx", workbook)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("got status %d: %s", response.StatusCode, data)
	}
	var started startedJob
	if err := json.Unmarshal(data, &started); err != nil {
		t.Fatal(err)
	}
	job := a.job(started)
	result, _ := job["result"].(object)
	equal(t, "status", job["status"], "completed")
	equal(t, "new records", result["stats"].(object)["inserted_groups"], 1.0)
	source := result["source_path"].(string)
	if filepath.Dir(source) != filepath.Join(a.Dir, "cache", "uploads") || !strings.HasSuffix(source, "_unsafe fixture.xlsx") {
		t.Errorf("the upload was saved as %s", source)
	}
	equal(t, "records", call[domain.StatsResult](a, "GET", "/api/stats", "", 200).TotalRecordGroups, int64(5))
}

func TestLargeRemovalNeedsAnApproval(t *testing.T) {
	a := setup(t)
	workbook, err := os.ReadFile(a.WriteWorkbook("shorter.xlsx", apptest.Sample()[1:]))
	if err != nil {
		t.Fatal(err)
	}
	_, data := a.upload("shorter.xlsx", workbook)
	var first startedJob
	if err := json.Unmarshal(data, &first); err != nil {
		t.Fatal(err)
	}
	records := func() int64 { return call[domain.StatsResult](a, "GET", "/api/stats", "", 200).TotalRecordGroups }

	refused := a.job(first)
	equal(t, "status", refused["status"], "failed")
	equal(t, "removal", refused["large_removal"], object{"removed": 1.0, "active": 4.0})
	equal(t, "records after the refusal", records(), int64(4))

	allowed := a.job(call[startedJob](a, "POST", "/api/jobs/"+first.JobID+"/allow-removal", "", 200))
	equal(t, "status", allowed["status"], "completed")
	equal(t, "file", allowed["target"], refused["target"])
	equal(t, "records after the approval", records(), int64(3))

	// Only a refused import can be repeated.
	path := "/api/jobs/" + allowed["id"].(string) + "/allow-removal"
	equal(t, "error", call[failure](a, "POST", path, "", 400).Error, "ValidationError")
	call[failure](a, "POST", "/api/jobs/missing/allow-removal", "", 404)
}

func TestImportRefusesOtherUploads(t *testing.T) {
	a := setup(t)
	// Larger than the server reads by itself after it answered.
	response, data := a.upload("notes.txt", bytes.Repeat([]byte("text"), 1<<20))
	if response.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), "Unsupported import file extension: .txt") {
		t.Errorf("got status %d: %s", response.StatusCode, data)
	}
	equal(t, "without a form", call[failure](a, "POST", "/api/imports", "{}", 422).Detail, "file is required.")
	header := http.Header{"Content-Type": {"multipart/form-data; boundary=x"}}
	for form, want := range map[string]string{
		"--x\r\nContent-Disposition: form-data; name=\"other\"\r\n\r\nvalue\r\n--x--\r\n":                   "file is required.",
		"--x\r\nContent-Disposition: form-data; name=\"file\"\r\n\r\nvalue\r\n--x--\r\n":                    "file must be a file.",
		"--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"\"\r\n\r\nvalue\r\n--x--\r\n":     "Uploaded file must have a filename.",
		"--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"cut.xlsx\"\r\n\r\nonly the start": "The uploaded file did not arrive completely.",
	} {
		_, data := a.send("POST", "/api/imports", header, strings.NewReader(form))
		var got failure
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		equal(t, form, got.Detail, want)
	}
}

func TestDownloadJobStreamsItsOutput(t *testing.T) {
	a := setup(t)
	gate := megatest.NewGate(t)
	a.Script(map[string]megatest.Reply{apptest.Link(1): {Stdout: "ダウンロード 50%\r", Gate: gate.Address(), Hold: true}})
	started := call[startedJob](a, "POST", "/api/downloads", `{"record_id_or_key": "1", "types": "mp4"}`, 200)

	request, err := http.NewRequestWithContext(t.Context(), "GET", a.url+"/api/jobs/"+started.JobID+"/events?after=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	equal(t, "content type", response.Header.Get("Content-Type"), "text/event-stream; charset=utf-8")
	// The output arrives while the command still runs.
	command := gate.Arrive()
	var types []string
	lines := bufio.NewScanner(response.Body)
	for lines.Scan() {
		if kind, ok := strings.CutPrefix(lines.Text(), "event: "); ok {
			types = append(types, kind)
		}
		if strings.HasPrefix(lines.Text(), "data: ") && strings.Contains(lines.Text(), "ダウンロード 50%") {
			command.Release()
		}
	}
	if err := lines.Err(); err != nil {
		t.Fatal(err)
	}
	equal(t, "events", types, []string{"running", "output", "completed"})

	job := call[object](a, "GET", "/api/jobs/"+started.JobID, "", 200)
	id := job["result"].(object)["download_id"]
	equal(t, "log", call[object](a, "GET", fmt.Sprint("/api/downloads/", id, "/log"), "", 200), object{"text": "ダウンロード 50%\n"})
	equal(t, "listed jobs", len(call[[]object](a, "GET", "/api/jobs?kind=download&active=false", "", 200)), 1)
	equal(t, "active jobs", len(call[[]object](a, "GET", "/api/jobs?active=true", "", 200)), 0)
	equal(t, "status", call[domain.RecordDetail](a, "GET", "/api/records/1", "", 200).Downloaded, "partial")
}

// An import on the command line can write while the server runs.
func TestDownloadFinishesAfterAnotherWriter(t *testing.T) {
	a := setup(t)
	gate := megatest.NewGate(t)
	a.Script(map[string]megatest.Reply{apptest.Link(4): {Gate: gate.Address(), Hold: true}})
	started := call[startedJob](a, "POST", "/api/downloads", `{"record_id_or_key": "2"}`, 200)
	command := gate.Arrive()

	// SQLite treats another connection like another process.
	database, err := sql.Open("sqlite", filepath.Join(a.Dir, "config", "recordtree.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)
	if _, err := database.ExecContext(t.Context(), `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	command.Release()
	for _, path := range []string{"/api/stats", "/api/records", "/api/records/2", "/api/downloads"} {
		call[object](a, "GET", path, "", 200)
	}
	equal(t, "status during the other write", call[object](a, "GET", "/api/jobs/"+started.JobID, "", 200)["status"], "running")
	if _, err := database.ExecContext(t.Context(), `ROLLBACK`); err != nil {
		t.Fatal(err)
	}

	equal(t, "status", a.job(started)["status"], "completed")
	equal(t, "record", call[domain.RecordDetail](a, "GET", "/api/records/2", "", 200).Downloaded, "all")
}

func TestResumeDownloadsTheRest(t *testing.T) {
	a := setup(t)
	a.Script(map[string]megatest.Reply{apptest.Link(2): {Exit: 1}})
	first := a.job(call[startedJob](a, "POST", "/api/downloads", `{"record_id_or_key": "1", "link_ids": [1, 2]}`, 200))
	equal(t, "first status", first["status"], "failed")
	a.Fake.Calls()
	a.Script(nil)
	resumed := a.job(call[startedJob](a, "POST", fmt.Sprintf("/api/downloads/%v/resume", first["result"].(object)["download_id"]), "", 200))
	equal(t, "second status", resumed["status"], "completed")
	equal(t, "links", a.Fake.Links(), []string{apptest.Link(2)})

	batch := a.job(call[startedJob](a, "POST", "/api/downloads/actor", `{"actor_id": 2, "count": "1"}`, 200))
	equal(t, "target", batch["target"], object{"actor_id": 2.0})
	equal(t, "records", batch["result"].(object)["selected_count"], 1.0)
}

func TestActorDownloadTakesThreeRecordsByDefault(t *testing.T) {
	a := setupWith(t, apptest.Larger())
	actor := call[[]domain.ActorSummary](a, "GET", "/api/actors?query=Other", "", 200)[0]
	batch := a.job(call[startedJob](a, "POST", "/api/downloads/actor", fmt.Sprintf(`{"actor_id": %d}`, actor.ID), 200))
	equal(t, "records", batch["result"].(object)["selected_count"], 3.0)
}

// The settings page and an edit of the file both change how many downloads run.
func TestDownloadLimitFollowsTheConfiguration(t *testing.T) {
	a := setup(t)
	gate := megatest.NewGate(t)
	held := megatest.Reply{Gate: gate.Address(), Hold: true}
	a.Script(map[string]megatest.Reply{apptest.Link(4): held, apptest.Link(5): held, apptest.Link(7): held})
	a.Configure(func(settings *config.Config) { settings.MaxConcurrentDownloads = 1 })
	start := func(body string) startedJob { return call[startedJob](a, "POST", "/api/downloads", body, 200) }
	status := func(job startedJob) any { return call[object](a, "GET", "/api/jobs/"+job.JobID, "", 200)["status"] }

	first := start(`{"record_id_or_key": "2"}`)
	second := start(`{"record_id_or_key": "3", "types": "zip"}`)
	one := gate.Arrive()
	equal(t, "with the limit 1", []any{status(first), status(second)}, []any{"running", "queued"})

	settings := call[object](a, "GET", "/api/settings", "", 200)["download"].(object)
	settings["max_concurrent_downloads"] = 2
	body, err := json.Marshal(object{"download": settings})
	if err != nil {
		t.Fatal(err)
	}
	call[object](a, "PUT", "/api/settings", string(body), 200)
	two := gate.Arrive()

	a.Configure(func(settings *config.Config) { settings.MaxConcurrentDownloads = 3 })
	third := start(`{"record_id_or_key": "4", "types": "mp4"}`)
	three := gate.Arrive()
	equal(t, "with the limit 3", []any{status(first), status(second), status(third)}, []any{"running", "running", "running"})
	for _, command := range []*megatest.Visitor{one, two, three} {
		command.Release()
	}
}

func TestMegaAccount(t *testing.T) {
	a := setup(t)
	a.Fake.SetScript(megatest.Script{Whoami: megatest.Reply{Stderr: "Not logged in.\n", Exit: 57}})
	status := call[domain.MegaAccountStatus](a, "GET", "/api/mega/status", "", 200)
	if status.Login.LoggedIn || !status.MegaLogin.Available {
		t.Errorf("got %+v", status)
	}
	a.Fake.Calls()
	a.Script(nil)
	_, answer := a.send("POST", "/api/mega/login", jsonHeader, strings.NewReader(`{"email": " user@example.com ", "password": "synthetic", "auth_code": "123456"}`))
	if strings.Contains(string(answer), "synthetic") || !strings.Contains(string(answer), `"logged_in":true`) {
		t.Errorf("got %s", answer)
	}
	equal(t, "command", a.Fake.Calls()[0], []string{"login", "--auth-code=123456", "--", "user@example.com", "synthetic"})
	a.Fake.SetScript(megatest.Script{Whoami: megatest.Reply{Stderr: "Not logged in.\n", Exit: 57}})
	a.Fake.Calls()
	if status := call[domain.MegaAccountStatus](a, "POST", "/api/mega/logout", "", 200); status.Login.LoggedIn {
		t.Errorf("got %+v after the logout", status)
	}
	equal(t, "commands of the logout", a.Fake.Calls(), [][]string{{"logout"}, {"whoami"}})
}

func TestBackupCanBeDownloaded(t *testing.T) {
	a := setup(t)
	backup := call[domain.BackupSummary](a, "POST", "/api/maintenance/backup", "", 200)
	name := filepath.Base(backup.Path)
	response, data := a.send("GET", "/api/maintenance/backups/"+name, nil, nil)
	equal(t, "size", int64(len(data)), backup.SizeBytes)
	for header, want := range map[string]string{
		"Content-Type": "application/vnd.sqlite3", "Content-Disposition": `attachment; filename="` + name + `"`,
		"Content-Length": fmt.Sprint(backup.SizeBytes), "Accept-Ranges": "bytes",
	} {
		equal(t, header, response.Header.Get(header), want)
	}
	if response.Header.Get("Last-Modified") == "" || response.Header.Get("Etag") == "" {
		t.Errorf("got headers %v", response.Header)
	}
	for _, path := range []string{"..%2Fconfig.toml", "recordtree-..%2F..%2Frecordtree-.sqlite3"} {
		if response, data := a.send("GET", "/api/maintenance/backups/"+path, nil, nil); response.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: got status %d: %s", path, response.StatusCode, data)
		}
	}
}

func TestOtherWebsitesCannotChangeAnything(t *testing.T) {
	a := setup(t)
	send := func(method string, header http.Header) int {
		response, _ := a.send(method, "/api/actors/1/favorite", header, nil)
		return response.StatusCode
	}
	equal(t, "another website", send("PUT", http.Header{"Sec-Fetch-Site": {"cross-site"}}), http.StatusForbidden)
	equal(t, "another website in an old browser", send("PUT", http.Header{"Origin": {"https://example.com"}}), http.StatusForbidden)
	equal(t, "the WebUI", send("PUT", http.Header{"Sec-Fetch-Site": {"same-origin"}}), http.StatusOK)
	// The development server passes requests on with another host name.
	equal(t, "the WebUI of the development server",
		send("PUT", http.Header{"Sec-Fetch-Site": {"same-origin"}, "Origin": {"http://localhost:5173"}}), http.StatusOK)
	equal(t, "a program", send("DELETE", nil), http.StatusOK)
	response, _ := a.send("GET", "/api/stats", http.Header{"Sec-Fetch-Site": {"cross-site"}}, nil)
	equal(t, "reading", response.StatusCode, http.StatusOK)
}

func TestWebUIFiles(t *testing.T) {
	manager, err := jobs.New(1)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{"index.html": {Data: []byte("<title>page</title>")}, "assets/app-1.js": {Data: []byte("run()")}}
	server := httptest.NewServer(New(app.New(), manager, files))
	defer server.Close()
	a := &api{t: t, url: server.URL}
	for _, test := range []struct {
		method, path string
		status       int
		contentType  string
		cache        string
	}{
		{"GET", "/", 200, "text/html; charset=utf-8", "no-cache"},
		{"HEAD", "/", 200, "text/html; charset=utf-8", "no-cache"},
		{"GET", "/assets/app-1.js", 200, "text/javascript; charset=utf-8", "public, max-age=31536000, immutable"},
		{"GET", "/assets/", 404, "application/json", ""},
		{"GET", "/missing", 404, "application/json", ""},
		{"GET", "/api/unknown", 404, "application/json", ""},
		{"POST", "/", 405, "application/json", ""},
	} {
		response, _ := a.send(test.method, test.path, nil, nil)
		got := []any{response.StatusCode, response.Header.Get("Content-Type"), response.Header.Get("Cache-Control")}
		equal(t, test.method+" "+test.path, got, []any{test.status, test.contentType, test.cache})
	}
}

func TestServeInterruptsRunningDownloads(t *testing.T) {
	e := apptest.Setup(t)
	service := app.New()
	defer service.Close()
	if _, err := service.Import(t.Context(), e.WriteWorkbook("sample.xlsx", apptest.Sample()), app.ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	gate := megatest.NewGate(t)
	e.Script(map[string]megatest.Reply{apptest.Link(4): {Gate: gate.Address(), Hold: true}})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	ended := make(chan error, 1)
	go func() { ended <- Serve(ctx, service, listener, nil) }()

	a := &api{e, t, service, nil, "http://" + listener.Addr().String()}
	started := call[startedJob](a, "POST", "/api/downloads", `{"record_id_or_key": "2"}`, 200)
	command := gate.Arrive()
	stop()
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	if !command.Ends(15 * time.Second) {
		t.Error("MEGAcmd still runs")
	}
	downloads, err := service.ListDownloads(t.Context(), app.DownloadFilter{}, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if downloads.Total != 1 || downloads.Items[0].Status != "interrupted" {
		t.Errorf("job %s left %+v", started.JobID, downloads.Items)
	}
}

// The WebUI has to start to show what is wrong.
func TestServeStartsWithAnUnusableConfiguration(t *testing.T) {
	e := apptest.Setup(t)
	if err := os.WriteFile(filepath.Join(e.Dir, "config", "config.toml"), []byte("downloads ="), 0o666); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	service := app.New()
	defer service.Close()
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- Serve(ctx, service, listener, fs.FS(nil)) }()
	a := &api{e, t, service, nil, "http://" + listener.Addr().String()}
	equal(t, "error", call[failure](a, "GET", "/api/settings", "", 400).Error, "ConfigError")
	stop()
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
}

func TestHealthAndInit(t *testing.T) {
	a := setup(t)
	equal(t, "health", call[object](a, "GET", "/api/health", "", 200), object{"status": "ok"})
	created := call[domain.InitResult](a, "POST", "/api/init", "", 200)
	equal(t, "schema version", created.SchemaVersion, "3")
	equal(t, "database", created.DatabasePath, filepath.Join(a.Dir, "config", "recordtree.sqlite3"))
}

func TestActorRoutes(t *testing.T) {
	a := setup(t)
	names := func(path string) (names []string) {
		for _, actor := range call[[]domain.ActorSummary](a, "GET", path, "", 200) {
			names = append(names, fmt.Sprint(actor.Name, " ", actor.RecordCount))
		}
		return names
	}
	equal(t, "search", names("/api/actors?query=api"), []string{"API Actor 1"})
	equal(t, "search with a limit", len(names("/api/actors?limit=2")), 2)
	page := func(query string) (names []string) {
		for _, actor := range call[domain.ActorPage](a, "GET", "/api/actors/page?"+query, "", 200).Items {
			names = append(names, actor.Name)
		}
		return names
	}
	equal(t, "page with a name", page("query=API"), []string{"API Actor"})
	equal(t, "sorted page", page("sort=name_desc"), []string{"夜空みらい", "API Actor", "alpha"})
	equal(t, "second page", page("page=2&page_size=2"), []string{"夜空みらい"})
	call[failure](a, "GET", "/api/actors/page?sort=bogus", "", 400)

	call[domain.ActorSummary](a, "PUT", "/api/actors/2/favorite", "", 200)
	actor := call[domain.ActorSummary](a, "GET", "/api/actors/2", "", 200)
	equal(t, "one actor", []any{actor.Name, actor.IsFavorite, actor.RecordCount}, []any{"夜空みらい", true, int64(2)})
	equal(t, "records", ids(call[[]domain.RecordSummary](a, "GET", "/api/actors/2/records", "", 200)), []int64{2, 4})
	equal(t, "records with a limit", ids(call[[]domain.RecordSummary](a, "GET", "/api/actors/2/records?limit=1", "", 200)), []int64{2})
}

func TestPlatformRoutes(t *testing.T) {
	a := setup(t)
	found := call[[]domain.SourceSummary](a, "GET", "/api/platforms?query=NICO", "", 200)
	if len(found) != 1 || found[0].Name != "niconico" || found[0].RecordCount != 2 {
		t.Fatalf("got %+v", found)
	}
	path := fmt.Sprint("/api/platforms/", found[0].ID)
	equal(t, "one platform", call[domain.SourceSummary](a, "GET", path, "", 200), found[0])
	equal(t, "records", ids(call[[]domain.RecordSummary](a, "GET", path+"/records", "", 200)), []int64{3, 1})
	equal(t, "records with a limit", ids(call[[]domain.RecordSummary](a, "GET", path+"/records?limit=1", "", 200)), []int64{3})
	equal(t, "search with a limit", len(call[[]domain.SourceSummary](a, "GET", "/api/platforms?limit=1", "", 200)), 1)
	page := call[domain.SourcePage](a, "GET", "/api/platforms/page?query=nico", "", 200)
	if page.Total != 1 || page.Items[0].Name != "niconico" || page.Items[0].RecordCount != 2 {
		t.Errorf("got the page %+v", page)
	}
	equal(t, "second page", len(call[domain.SourcePage](a, "GET", "/api/platforms/page?page=2&page_size=1", "", 200).Items), 1)
	equal(t, "counts", call[map[string]int](a, "GET", fmt.Sprint("/api/platforms/undownloaded-counts?ids=", found[0].ID), "", 200),
		map[string]int{fmt.Sprint(found[0].ID): 2})
	call[failure](a, "GET", "/api/platforms/999", "", 404)
}

func TestSearchAndPlanSkipDownloadedLinks(t *testing.T) {
	a := setup(t)
	search := func(path string) []int64 { return ids(call[[]domain.RecordSummary](a, "GET", path, "", 200)) }
	equal(t, "title", search("/api/records/search/title?query=asmr"), []int64{1})
	equal(t, "source", search("/api/records/search/source?query=nico&limit=1"), []int64{3})

	a.job(call[startedJob](a, "POST", "/api/downloads", `{"record_id_or_key": "1", "types": "mp4"}`, 200))
	a.job(call[startedJob](a, "POST", "/api/downloads", `{"record_id_or_key": "2"}`, 200))
	plan := call[domain.DownloadPlan](a, "POST", "/api/records/1/download-plan", `{"types": ["mp4", "m4a"], "only_undownloaded": true}`, 200)
	if len(plan.SelectedLinks) != 1 || *plan.SelectedLinks[0].FileType != ".m4a" {
		t.Errorf("got the links %+v", plan.SelectedLinks)
	}
	equal(t, "undownloaded records", ids(call[domain.RecordPage](a, "GET", "/api/records?only_undownloaded=true", "", 200).Items), []int64{3, 1, 4})
	equal(t, "all records", ids(call[domain.RecordPage](a, "GET", "/api/records?only_undownloaded=false", "", 200).Items), []int64{3, 2, 1, 4})
}

func TestSettingsKeepTheirFields(t *testing.T) {
	a := setup(t)
	want := object{
		"max_concurrent_downloads": 4.0, "folder_template": "{title_safe}", "safety_margin_percent": 7.0,
		"minimum_free_space_mb": 2048.0, "include_par2_by_default": true,
	}
	body, err := json.Marshal(object{"download": want})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "answer", call[object](a, "PUT", "/api/settings", string(body), 200)["download"], any(want))
	settings := call[object](a, "GET", "/api/settings", "", 200)
	equal(t, "settings", settings["download"], any(want))
	if variables, ok := settings["variables"].(object); !ok || variables["title_safe"] == nil {
		t.Errorf("got the variables %v", settings["variables"])
	}
}

// An actor batch and a resumed download take their place in the same queue.
func TestDownloadLimitHoldsForBatchesAndResumes(t *testing.T) {
	a := setup(t)
	a.Script(map[string]megatest.Reply{apptest.Link(1): {Exit: 1}})
	failed := a.job(call[startedJob](a, "POST", "/api/downloads", `{"record_id_or_key": "1", "types": "mp4"}`, 200))
	resume := fmt.Sprintf("/api/downloads/%v/resume", failed["result"].(object)["download_id"])

	gate := megatest.NewGate(t)
	held := megatest.Reply{Gate: gate.Address(), Hold: true}
	a.Script(map[string]megatest.Reply{apptest.Link(1): held, apptest.Link(4): held, apptest.Link(5): held})
	status := func(job startedJob) any { return call[object](a, "GET", "/api/jobs/"+job.JobID, "", 200)["status"] }
	for _, start := range []struct{ path, body string }{{"/api/downloads/actor", `{"actor_id": 2, "count": 1}`}, {resume, ""}} {
		if err := a.jobs.SetMaxDownloads(8); err != nil {
			t.Fatal(err)
		}
		a.Configure(func(settings *config.Config) { settings.MaxConcurrentDownloads = 1 })
		first := call[startedJob](a, "POST", "/api/downloads", `{"record_id_or_key": "3", "types": "zip"}`, 200)
		one := gate.Arrive()
		if err := a.jobs.SetMaxDownloads(8); err != nil { // Only the request itself can bring the limit back.
			t.Fatal(err)
		}
		second := call[startedJob](a, "POST", start.path, start.body, 200)
		equal(t, start.path, []any{status(first), status(second)}, []any{"running", "queued"})
		one.Release()
		gate.Arrive().Release()
		a.job(second)
	}
}

func TestMaintenanceRoutes(t *testing.T) {
	a := setup(t)
	summary := func() domain.MaintenanceSummary {
		return call[domain.MaintenanceSummary](a, "GET", "/api/maintenance/summary", "", 200)
	}
	before := summary()
	if before.LatestBackup != nil || before.Stats.TotalRecordGroups != 4 || len(before.Checks) == 0 {
		t.Errorf("got the summary %+v", before)
	}
	equal(t, "backups", len(call[[]domain.BackupSummary](a, "GET", "/api/maintenance/backups", "", 200)), 0)
	first := call[domain.BackupSummary](a, "POST", "/api/maintenance/backup", "", 200)
	// The names of backups hold their time in seconds.
	older := filepath.Join(filepath.Dir(first.Path), "recordtree-20200101T000000Z.sqlite3")
	if err := os.Rename(first.Path, older); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(older, time.Unix(0, 0), time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	newest := call[domain.BackupSummary](a, "POST", "/api/maintenance/backup", "", 200)
	var paths []string
	for _, backup := range call[[]domain.BackupSummary](a, "GET", "/api/maintenance/backups", "", 200) {
		paths = append(paths, backup.Path)
	}
	equal(t, "backups, newest first", paths, []string{newest.Path, older})
	if latest := summary().LatestBackup; latest == nil || latest.Path != newest.Path {
		t.Errorf("got the latest backup %+v", latest)
	}

	if integrity := call[domain.IntegrityResult](a, "POST", "/api/maintenance/integrity-check", "", 200); !integrity.OK || integrity.QuickCheck != "ok" {
		t.Errorf("got %+v", integrity)
	}
	equal(t, "orphans", call[domain.OrphanReport](a, "GET", "/api/maintenance/orphans", "", 200), domain.OrphanReport{OK: true})
	// The page shows the messages.
	for action, word := range map[string]string{"analyze": "refreshed", "vacuum": "vacuum"} {
		result := call[domain.MaintenanceActionResult](a, "POST", "/api/maintenance/"+action, "", 200)
		if !result.OK || !strings.Contains(strings.ToLower(result.Message), word) {
			t.Errorf("%s: got %+v", action, result)
		}
	}
}

func TestImportHistory(t *testing.T) {
	a := setup(t)
	records := append(apptest.Sample(), apptest.Record{Actor: "New actor", Date: "2026-13-01", Title: "Impossible date", FirstFile: 20, Files: []string{"mp4"}})
	workbook, err := os.ReadFile(a.WriteWorkbook("changed.xlsx", records))
	if err != nil {
		t.Fatal(err)
	}
	upload := func(name string, content []byte) object {
		_, data := a.upload(name, content)
		var started startedJob
		if err := json.Unmarshal(data, &started); err != nil {
			t.Fatal(err)
		}
		return a.job(started)
	}
	progress := upload("changed.xlsx", workbook)["progress"].(object)
	if progress["phase"] != "Writing" || progress["total_rows"] == 0.0 || progress["completed_rows"] != progress["total_rows"] {
		t.Errorf("got the progress %v at the end", progress)
	}
	equal(t, "status of a damaged file", upload("damaged.xlsx", []byte("no workbook"))["status"], "failed")

	failed := call[domain.ImportPage](a, "GET", "/api/imports?status=failed", "", 200)
	if failed.Total != 1 || failed.Items[0].ID != 3 || !strings.HasSuffix(failed.Items[0].SourceFileName, "_damaged.xlsx") {
		t.Errorf("got the failed imports %+v", failed)
	}
	equal(t, "second page", call[domain.ImportPage](a, "GET", "/api/imports?page=2&page_size=2", "", 200).Items[0].ID, int64(1))
	if notes := failed.Items[0].Notes; notes == nil || *notes == "" {
		t.Error("the failed import does not say why it failed")
	}
	one := call[domain.ImportDetail](a, "GET", "/api/imports/2", "", 200)
	if one.ID != 2 || one.Status != "completed_with_errors" || one.ErrorCount != 1 {
		t.Errorf("got the import %+v", one)
	}
	errors := call[domain.ImportErrorPage](a, "GET", "/api/imports/2/errors", "", 200)
	if errors.Total != 1 || *errors.Items[0].RowNumber != 6 || errors.Items[0].ErrorType != "date_invalid" {
		t.Errorf("got the errors %+v", errors)
	}
	for _, path := range []string{"/api/imports/999", "/api/imports/999/errors"} {
		equal(t, path, call[failure](a, "GET", path, "", 404).Error, "NotFoundError")
	}
}

func TestDownloadHistory(t *testing.T) {
	a := setup(t)
	folder := filepath.Join(a.Dir, "chosen folder")
	a.Script(map[string]megatest.Reply{apptest.Link(5): {Stderr: "broken\n", Exit: 9}})
	a.job(call[startedJob](a, "POST", "/api/downloads", `{"record_id_or_key": "2"}`, 200))
	body, err := json.Marshal(object{"record_id_or_key": "3", "types": "zip", "output": folder})
	if err != nil {
		t.Fatal(err)
	}
	a.job(call[startedJob](a, "POST", "/api/downloads", string(body), 200))

	failed := call[domain.DownloadPage](a, "GET", "/api/downloads?status=failed", "", 200)
	if failed.Total != 1 || failed.Items[0].RecordTitle != "Beta [draft] title" || failed.Items[0].FailedCount != 1 {
		t.Fatalf("got the failed downloads %+v", failed)
	}
	equal(t, "downloads of a record", call[domain.DownloadPage](a, "GET", "/api/downloads?record_id=2", "", 200).Items[0].ID, int64(1))
	one := call[domain.DownloadDetail](a, "GET", "/api/downloads/2", "", 200)
	equal(t, "folder", one.OutputDir, folder)
	if one.Actor != "alpha" || one.RequestJSON == nil || one.LogPath == nil {
		t.Errorf("got the download %+v", one)
	}
	items := call[[]domain.DownloadItemDetail](a, "GET", "/api/downloads/2/items", "", 200)
	if len(items) != 1 || items[0].LinkID != 5 || items[0].Status != "failed" {
		t.Errorf("got the items %+v", items)
	}
	for _, path := range []string{"/api/downloads/999", "/api/downloads/999/items", "/api/downloads/999/log"} {
		equal(t, path, call[failure](a, "GET", path, "", 404).Error, "NotFoundError")
	}
}
