package httpapi

import (
	"bufio"
	"bytes"
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/yexca/recordtree/internal/app/apptest"
	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/mega/megatest"
)

// exchange is a request for both implementations. {job} and {backup} in its path stand for the
// newest job and backup.
type exchange struct {
	method, path string
	body         string            // JSON, or the content of the file when there is a file name.
	file         string            // Name of an uploaded file.
	header       map[string]string // Replaces the content type.
}

// side is one implementation with its server.
type side struct {
	url         string
	dirs        []string // Of both sides, because the library names files of the Go side.
	job, backup string
}

// TestAPIInBothImplementations sends the same requests to the Python and the Go server, which work
// on copies of one library, and compares the answers. `make go-parity` sets the variable to a
// Python command.
func TestAPIInBothImplementations(t *testing.T) {
	python := strings.Fields(os.Getenv("RECORDTREE_PYTHON"))
	if len(python) == 0 {
		t.Skip("RECORDTREE_PYTHON is not set")
	}
	repository, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	a := setupWith(t, apptest.Larger())
	a.Configure(func(settings *config.Config) { settings.MaxConcurrentDownloads = 1 })
	service := newServer(a.app, a.jobs, nil)

	// Python works in a folder of its own with a copy of the library.
	pythonDir := a.Copy()
	port, routes := startPython(t, python, repository, pythonDir)
	dirs := []string{a.Dir, pythonDir}
	goSide, pythonSide := &side{url: a.url, dirs: dirs}, &side{url: fmt.Sprint("http://127.0.0.1:", port), dirs: dirs}

	unused := map[string]bool{}
	for _, route := range routes {
		request := httptest.NewRequest(route[0], regexp.MustCompile(`\{\w+\}`).ReplaceAllString(route[1], "1"), nil)
		if _, pattern := service.mux.Handler(request); pattern != route[0]+" "+route[1] {
			t.Errorf("%s %s is served by %q", route[0], route[1], pattern)
		}
		unused[route[0]+" "+route[1]] = true
	}
	workbook, err := os.ReadFile(a.WriteWorkbook("changed.xlsx", append(apptest.Larger()[1:], apptest.Record{
		Actor: "New actor", Date: "2026-03-01", Title: "New title", Source: "YouTube", FirstFile: 20, Files: []string{"mp4"},
	})))
	if err != nil {
		t.Fatal(err)
	}

	for _, step := range parityExchanges(a.Dir, pythonDir, string(workbook)) {
		if step.script != nil {
			step.script(a)
		}
		for _, request := range step.exchanges {
			_, pattern := service.mux.Handler(httptest.NewRequest(request.method, strings.NewReplacer("{", "", "}", "").Replace(request.path), nil))
			delete(unused, pattern)
			got, want := goSide.answer(t, request), pythonSide.answer(t, request)
			if got != want {
				from := 0 // Shortly before the first difference.
				for from < min(len(got), len(want)) && got[from] == want[from] {
					from++
				}
				from = max(from-100, 0)
				t.Errorf("%s %s %.200q\nGo:     %.400s\nPython: %.400s", request.method, request.path, request.body, got[from:], want[from:])
			}
		}
	}
	for route := range unused {
		t.Errorf("no request for %s", route)
	}
}

// startPython starts the Python server for the length of the test.
func startPython(t *testing.T, python []string, repository, dir string) (port int, routes [][2]string) {
	t.Helper()
	command := exec.Command(python[0], append(python[1:], filepath.Join(repository, "scripts", "go_app_parity.py"), "serve", dir)...)
	command.Dir = repository // Where uv finds the project.
	var stderr bytes.Buffer
	command.Stderr = &stderr
	stdin, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stdin.Close()
		if err := command.Wait(); err != nil {
			t.Errorf("Python server: %v\n%s", err, &stderr)
		}
	})
	line, err := bufio.NewReader(stdout).ReadBytes('\n')
	if err != nil {
		t.Fatalf("start the Python server: %v\n%s", err, &stderr)
	}
	var started struct {
		Port   int         `json:"port"`
		Routes [][2]string `json:"routes"`
	}
	if err := json.Unmarshal(line, &started); err != nil {
		t.Fatal(err)
	}
	return started.Port, started.Routes
}

// step is a group of requests after a change of what the fake MEGAcmd does.
type step struct {
	script    func(a *api)
	exchanges []exchange
}

func get(paths ...string) (exchanges []exchange) {
	for _, path := range paths {
		exchanges = append(exchanges, exchange{method: "GET", path: path})
	}
	return exchanges
}

func send(method, path string, bodies ...string) (exchanges []exchange) {
	for _, body := range bodies {
		exchanges = append(exchanges, exchange{method: method, path: path, body: body})
	}
	return exchanges
}

// join puts the requests of an endpoint with several queries or bodies in one list.
func join(lists ...[]exchange) (all []exchange) {
	for _, list := range lists {
		all = append(all, list...)
	}
	return all
}

func queries(path string, queries ...string) []exchange {
	for i, query := range queries {
		queries[i] = path + "?" + query
	}
	return get(queries...)
}

func parityExchanges(goDir, pythonDir, workbook string) []step {
	settings := func(change string) string {
		values := map[string]any{
			"folder_template": "{actor_safe_name}/{record_group_id}", "safety_margin_percent": 5, "minimum_free_space_mb": 0,
			"include_par2_by_default": false, "max_concurrent_downloads": 1,
		}
		var changes map[string]any
		if err := json.Unmarshal([]byte(change), &changes); err != nil {
			panic(err)
		}
		maps.Copy(values, changes)
		data, err := json.Marshal(map[string]any{"download": values}, json.Deterministic(true))
		if err != nil {
			panic(err)
		}
		return string(data)
	}
	search := url.QueryEscape("図書館")
	numbers := []string{"0", "-1", "+2", " 2 ", "2.0", "2.5", "1_0", "x", "", "２", "1e1"}
	each := func(path, name string, values ...string) []exchange {
		var list []string
		for _, value := range values {
			list = append(list, name+"="+url.QueryEscape(value))
		}
		return queries(path, list...)
	}
	booleans := []string{"true", "TRUE", "on", "Yes", "y", "t", "1", "0", "off", "No", "n", "f", "false", "2", "", " true", "x"}
	planBodies := []string{
		`{}`, `{"types": "mp4, .M4A"}`, `{"types": ["mp4", "m4a"]}`, `{"types": []}`, `{"types": ""}`, `{"types": null}`, `{"types": 1}`, `{"types": [1]}`,
		`{"include_par2": true}`, `{"include_par2": "yes"}`, `{"include_par2": 1}`, `{"include_par2": 1.0}`, `{"include_par2": 2}`, `{"include_par2": null}`, `{"include_par2": []}`,
		`{"only_undownloaded": "off"}`, `{"link_ids": []}`, `{"link_ids": [3, 1, 1]}`, `{"link_ids": ["2", 1.0, true]}`, `{"link_ids": [1.5]}`, `{"link_ids": [99]}`, `{"link_ids": null}`,
		`{"link_ids": 1}`, `{"output": "chosen"}`, `{"output": "  "}`, `{"output": null}`, `{"output": 1}`, `{"output": "a", "output": "b"}`, `{"unknown": 1}`,
		`{"types": "zip"}`, `{"record_id_or_key": "2"}`, `[]`, `null`, `"text"`, `{`, ``, "\ufeff{}",
	}
	upload := func(name, content string) exchange {
		return exchange{method: "POST", path: "/api/imports", file: name, body: content}
	}
	jobEnd := get("/api/jobs/{job}/events", "/api/jobs/{job}", "/api/jobs/{job}/events?after=2", "/api/jobs/{job}/events?after=-5", "/api/jobs")

	return []step{
		{exchanges: join(
			get("/api/health", "/api/doctor", "/api/stats", "/api/settings", "/api/unknown", "/api/jobs", "/api/downloads", "/api/maintenance/backups"),
			send("POST", "/api/init", ""), send("POST", "/api/stats", ""), send("DELETE", "/api/records/1", ""), send("PUT", "/api/downloads", "{}"),

			get("/api/actors", "/api/actors/1", "/api/actors/2/records", "/api/actors/99", "/api/actors/99/records", "/api/actors/0", "/api/actors/x", "/api/actors/1.0", "/api/actors/page"),
			queries("/api/actors", "query=a", "query=A&limit=1", "query=%20", "query="+search, "query=%25", "query=_", "query=a&query=api", "query=%FF"),
			each("/api/actors", "limit", numbers...),
			queries("/api/actors/page", "query=API", "sort=name_desc", "sort=records_desc", "sort=x", "sort=", "page=2&page_size=2", "page=9", "page_size=501", "page_size=500"),
			each("/api/actors/page", "page", numbers...), each("/api/actors/page", "favorites_first", booleans...), each("/api/actors/page", "favorites_only", booleans...),
			get("/api/actors/undownloaded-counts"),
			each("/api/actors/undownloaded-counts", "ids", "1", "1,2, 3,", ",", "99,1", "1,1", "x", "0", "-1", "1.0", "+1"),

			get("/api/platforms", "/api/platforms/1", "/api/platforms/1/records", "/api/platforms/99", "/api/platforms/99/records", "/api/platforms/x", "/api/platforms/page", "/api/platforms/undownloaded-counts"),
			queries("/api/platforms", "query=NICO", "query=nico&limit=0"), queries("/api/platforms/page", "query=nico", "page_size=1&page=2", "page=0"),
			queries("/api/platforms/undownloaded-counts", "ids=1,2", "ids=a"), queries("/api/platforms/1/records", "limit=1", "limit=x"),

			get("/api/records", "/api/records/1", "/api/records/4", "/api/records/99", "/api/records/x", "/api/records/"+url.PathEscape("図書館"), "/api/records/status-counts"),
			queries("/api/records", "title=asmr", "title="+search, "actor=api", "actor_id=2", "actor_id=", "actor_id=99", "source=nico", "source="+url.QueryEscape("ツイキャス"),
				"date_from=2026-01-02", "date_to=2026-01-02", "date_from=2026-02-01&date_to=2026-01-01", "date_from=x", "date_to=2026-13-01", "file_type=m4a", "file_type=.MP4", "file_type=x",
				"downloaded=none", "downloaded=all", "downloaded=x", "downloaded=", "record_id=2", "record_id=0", "record_id=x", "title=a;b", "title=a%3Bb", "page_size=2&page=2",
				"unknown=1", "actor=api&title=asmr&source=nico&date_from=2026-01-01&date_to=2026-01-31&downloaded=none&file_type=m4a&only_undownloaded=True&page=1&page_size=25"),
			each("/api/records", "sort", "delivered_desc", "delivered_asc", "size_desc", "size_asc", "title_asc", "title_desc", "id_asc", "id_desc", "", "ID_ASC", "rg.id; DROP TABLE"),
			each("/api/records", "only_undownloaded", booleans...), each("/api/records", "record_id", numbers...),
			queries("/api/records/status-counts", "title=asmr", "actor_id=2", "actor_id=x", "date_from=x", "file_type=mp4", "record_id=1", "source=nico"),
			get("/api/records/search/title", "/api/records/search/source", "/api/records/search/date", "/api/records/undownloaded"),
			queries("/api/records/search/title", "query=asmr", "query=upload", "query="+search+"&limit=1", "limit=0", "query=x&limit=x"),
			queries("/api/records/search/source", "query=NICO", "query=", "query=nico&limit=-1"),
			queries("/api/records/search/date", "from=2026-01-01", "to=2026-01-02", "from=2026-01-01&to=2026-01-31&limit=1", "from=x", "from=2026-02-01&to=2026-01-01"),
			queries("/api/records/undownloaded", "actor=api", "actor_id=2", "actor_id=x", "source=nico&limit=1", "limit=0", "actor_id=99"),
			send("POST", "/api/records/1/download-plan", planBodies...), send("POST", "/api/records/99/download-plan", "{}"), send("POST", "/api/records/3/download-plan", "{}"),

			send("PUT", "/api/actors/2/favorite", ""), get("/api/actors/page?favorites_first=1", "/api/actors/page?favorites_only=1", "/api/actors/2"),
			send("DELETE", "/api/actors/2/favorite", ""), send("PUT", "/api/actors/99/favorite", ""), send("PUT", "/api/actors/x/favorite", ""),

			get("/api/imports", "/api/imports/1", "/api/imports/1/errors", "/api/imports/99", "/api/imports/0", "/api/imports/x", "/api/imports/99/errors", "/api/imports/0/errors"),
			queries("/api/imports", "status=completed", "status=failed", "status=x", "status=", "page=0", "page_size=0", "page=2"),
			queries("/api/imports/1/errors", "page=2&page_size=5", "page_size=x", "page_size=0"),
		)},
		{exchanges: join(
			[]exchange{upload("notes.txt", "text"), upload("export", "text"), upload("...", "text"), {method: "POST", path: "/api/imports", body: "{}"}, {method: "POST", path: "/api/imports"}},
			[]exchange{upload("../図 my export.xlsx", workbook)}, jobEnd,
			get("/api/stats", "/api/records", "/api/actors/page", "/api/platforms/page", "/api/imports", "/api/records/1", "/api/records/15"),
			[]exchange{upload("broken.xlsx", "not a workbook")}, jobEnd, get("/api/imports", "/api/imports/3", "/api/jobs?kind=import", "/api/jobs?kind=download"),
		)},
		{
			script: func(a *api) {
				a.Script(map[string]megatest.Reply{apptest.Link(4): {Stdout: "one ✓\n100%\n"}, apptest.Link(6): {Stderr: "broken\n", Exit: 9}})
			},
			exchanges: join(
				send("POST", "/api/downloads", ``, `{}`, `[]`, `{"record_id_or_key": 1}`, `{"record_id_or_key": null}`, `{"record_id_or_key": "2", "types": 5}`),
				send("POST", "/api/downloads", `{"record_id_or_key": "2"}`), jobEnd, get("/api/downloads/1/log", "/api/records/2", "/api/stats"),
				send("POST", "/api/downloads", `{"record_id_or_key": "3", "types": ["zip", "txt"], "output": "chosen folder"}`), jobEnd,
				get("/api/downloads/2/items", "/api/downloads/2/log", "/api/downloads/2"),
				send("POST", "/api/downloads/2/resume", ""), jobEnd,
				send("POST", "/api/downloads", `{"record_id_or_key": "3", "link_ids": [5, "6"], "include_par2": "on", "only_undownloaded": 0}`), jobEnd,
				send("POST", "/api/downloads", `{"record_id_or_key": "missing"}`), jobEnd,
				send("POST", "/api/downloads/actor", `{}`, `{"actor_id": "x"}`, `{"actor_id": 2, "count": null}`, `{"actor_id": 2.5}`),
				send("POST", "/api/downloads/actor", `{"actor_id": "2", "types": "mp4", "output": " "}`), jobEnd,
				send("POST", "/api/downloads/actor", `{"actor_id": 99, "count": 1.0}`), jobEnd,
				send("POST", "/api/downloads/actor", `{"actor_id": 2, "count": 0}`), jobEnd,
				send("POST", "/api/downloads/99/resume", ""), send("POST", "/api/downloads/0/resume", ""), send("POST", "/api/downloads/x/resume", ""),
				get("/api/downloads", "/api/downloads/99", "/api/downloads/0", "/api/downloads/x", "/api/downloads/99/items", "/api/downloads/0/items", "/api/downloads/99/log", "/api/downloads/0/log"),
				queries("/api/downloads", "status=failed", "status=completed&page_size=1", "status=x", "record_id=3", "record_id=0", "record_id=x", "page=0", "page_size=501"),
				get("/api/jobs/missing", "/api/jobs/missing/events", "/api/jobs/{job}/events?after=x", "/api/jobs?kind=x", "/api/jobs?kind=", "/api/jobs?kind=download&active=false"),
				each("/api/jobs", "active", "true", "0", "x", ""),
				get("/api/records?downloaded=partial", "/api/records?downloaded=all", "/api/records?only_undownloaded=1", "/api/records/status-counts", "/api/actors/undownloaded-counts?ids=2,3"),
			),
		},
		{
			script: func(a *api) {
				a.Fake.SetScript(megatest.Script{Whoami: megatest.Reply{Stderr: "Not logged in.\n", Exit: 57}, Login: megatest.Reply{Stderr: "wrong\n", Exit: 3}})
			},
			exchanges: join(
				get("/api/mega/status", "/api/doctor"),
				send("POST", "/api/downloads", `{"record_id_or_key": "2"}`), jobEnd,
				send("POST", "/api/mega/login", `{}`, `{"email": "user@example.com"}`, `{"email": 1, "password": "x"}`, `{"email": " ", "password": "x"}`,
					`{"email": "user@example.com", "password": ""}`, `{"email": "user@example.com", "password": "synthetic"}`, `{"email": "a", "password": "b", "auth_code": 1}`),
			),
		},
		{
			script: func(a *api) { a.Script(nil) },
			exchanges: join(
				send("POST", "/api/mega/login", `{"email": " user@example.com ", "password": "synthetic", "auth_code": null}`, `{"email": "user@example.com", "password": "synthetic", "auth_code": "123456"}`),
				get("/api/mega/status"), send("POST", "/api/mega/logout", ""),

				send("PUT", "/api/settings", ``, `{}`, `{"download": null}`, `{"download": {}}`, `{"download": {"folder_template": "x"}}`,
					settings(`{"max_concurrent_downloads": 0}`), settings(`{"max_concurrent_downloads": 9}`), settings(`{"max_concurrent_downloads": 1.5}`), settings(`{"max_concurrent_downloads": true}`),
					settings(`{"max_concurrent_downloads": "2"}`), settings(`{"max_concurrent_downloads": null}`), strings.Replace(settings(`{}`), `"max_concurrent_downloads":1`, `"max_concurrent_downloads":2.0`, 1),
					settings(`{"folder_template": ""}`), settings(`{"folder_template": "{x}"}`), settings(`{"folder_template": "../{title}"}`), settings(`{"folder_template": 1}`),
					settings(`{"safety_margin_percent": -1}`), settings(`{"safety_margin_percent": "7"}`), settings(`{"safety_margin_percent": 1.5}`), settings(`{"minimum_free_space_mb": -1}`),
					settings(`{"include_par2_by_default": "x"}`), settings(`{"folder_template": "/{source}//{title}/", "include_par2_by_default": "yes", "max_concurrent_downloads": 8}`),
					strings.Replace(settings(`{}`), `"max_concurrent_downloads":1,`, ``, 1)),
				get("/api/settings"), send("POST", "/api/records/1/download-plan", "{}"),

				get("/api/maintenance/summary"), send("POST", "/api/maintenance/backup", ""),
				get("/api/maintenance/backups", "/api/maintenance/backups/{backup}", "/api/maintenance/summary", "/api/maintenance/backups/x", "/api/maintenance/backups/recordtree-x.sqlite3"),
				get("/api/maintenance/orphans"), send("POST", "/api/maintenance/integrity-check", ""), send("POST", "/api/maintenance/analyze", ""), send("POST", "/api/maintenance/vacuum", ""),
			),
		},
		{
			script: func(a *api) {
				for _, dir := range []string{goDir, pythonDir} {
					if err := os.WriteFile(filepath.Join(dir, "config", "config.toml"), []byte("[paths]\ndatabase = 'config/missing.sqlite3'\n"), 0o666); err != nil {
						a.t.Fatal(err)
					}
				}
			},
			exchanges: join(
				get("/api/stats", "/api/records", "/api/downloads/1", "/api/maintenance/orphans"),
				send("POST", "/api/maintenance/backup", ""), send("PUT", "/api/actors/1/favorite", ""), send("POST", "/api/records/1/download-plan", "{}"),
			),
		},
		{
			script: func(a *api) {
				for _, dir := range []string{goDir, pythonDir} {
					if err := os.WriteFile(filepath.Join(dir, "config", "config.toml"), []byte("[paths\n"), 0o666); err != nil {
						a.t.Fatal(err)
					}
				}
			},
			exchanges: join(
				get("/api/stats", "/api/settings", "/api/doctor", "/api/mega/status", "/api/maintenance/summary", "/api/maintenance/backups"),
				send("POST", "/api/init", ""), send("POST", "/api/downloads", `{"record_id_or_key": "2"}`), send("PUT", "/api/settings", settings(`{}`)),
			),
		},
	}
}

// answer sends a request and returns what must be equal in both implementations.
func (s *side) answer(t testing.TB, request exchange) string {
	t.Helper()
	path := strings.NewReplacer("{job}", s.job, "{backup}", s.backup).Replace(request.path)
	contentType, body := "", io.Reader(strings.NewReader(request.body))
	if request.file != "" {
		var form bytes.Buffer
		writer := multipart.NewWriter(&form)
		part, err := writer.CreateFormFile("file", request.file)
		if err != nil {
			t.Fatal(err)
		}
		part.Write([]byte(request.body))
		writer.Close()
		contentType, body = writer.FormDataContentType(), &form
	} else if request.body != "" {
		contentType = "application/json"
	}
	message, err := http.NewRequestWithContext(t.Context(), request.method, s.url+path, body)
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		message.Header.Set("Content-Type", contentType)
	}
	response, err := http.DefaultClient.Do(message)
	if err != nil {
		t.Fatalf("%s %s: %v", request.method, path, err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	head := fmt.Sprint(response.StatusCode, " ", response.Header.Get("Content-Type"), " ")
	switch {
	case response.StatusCode == http.StatusUnprocessableEntity:
		// Python sends a list that the WebUI cannot show. The other tests check the text of Go.
		return head
	case strings.HasPrefix(string(data), "SQLite format 3"):
		return head + fmt.Sprint("database ", response.Header.Get("Content-Length") == fmt.Sprint(len(data)), " ",
			s.normalize(response.Header.Get("Content-Disposition")), " ", response.Header.Get("Accept-Ranges"))
	case strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream"):
		return head + s.events(t, string(data))
	}
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return head + string(data)
	}
	if answer, ok := value.(object); ok && request.method == "POST" && response.StatusCode == http.StatusOK {
		if id, ok := answer["job_id"].(string); ok {
			s.job = id
		}
		if path, ok := answer["path"].(string); ok {
			s.backup = filepath.Base(path)
		}
	}
	return head + s.json(t, value)
}

// events returns the events of a stream.
func (s *side) events(t testing.TB, stream string) string {
	t.Helper()
	var list []any
	for event := range strings.SplitSeq(strings.TrimSuffix(stream, "\n\n"), "\n\n") {
		id, rest, _ := strings.Cut(event, "\nevent: ")
		kind, data, ok := strings.Cut(rest, "\ndata: ")
		var value object
		if err := json.Unmarshal([]byte(data), &value); !ok || err != nil {
			t.Fatalf("unexpected event %q: %v", event, err)
		}
		if id != fmt.Sprint("id: ", value["index"]) || kind != value["type"] {
			t.Errorf("the fields of the event differ from its data: %q", event)
		}
		list = append(list, value)
	}
	return s.json(t, list)
}

func (s *side) json(t testing.TB, value any) string {
	t.Helper()
	data, err := json.Marshal(stable(value), json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	return s.normalize(string(data))
}

// stable removes from a decoded answer what depends on the time and the size of files.
func stable(value any) any {
	switch value := value.(type) {
	case []any:
		var list []any
		for _, item := range value {
			item = stable(item)
			event, ok := item.(object)
			if !ok || event["index"] == nil {
				list = append(list, item)
				continue
			}
			// How often progress is reported and how output is split depends on the time.
			delete(event, "index")
			if len(list) > 0 {
				last, _ := list[len(list)-1].(object)
				if last["type"] == "progress" && event["type"] == "progress" {
					list[len(list)-1] = event
					continue
				}
				if last["type"] == "output" && event["type"] == "output" {
					text := fmt.Sprint(last["data"].(object)["chunk"], event["data"].(object)["chunk"])
					last["data"] = object{"chunk": text}
					continue
				}
			}
			list = append(list, item)
		}
		return list
	case object:
		for name, member := range value {
			_, isNumber := member.(float64)
			if isNumber && (name == "free_bytes_before" || name == "database_size_bytes" || name == "size_bytes" && value["path"] != nil) {
				value[name] = "a size"
				continue
			}
			if name == "status" && value["job_id"] != nil {
				value[name] = "any" // The job may already run.
				continue
			}
			value[name] = stable(member)
		}
	}
	return value
}

var variable = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	{regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|\+00:00)`), "<time>"},
	{regexp.MustCompile(`\d{8}T\d{6}Z`), "<time>"},
	{regexp.MustCompile(`"[0-9a-f]{32}"`), `"<job>"`},
	{regexp.MustCompile(`[0-9a-f]{12}_`), "<token>_"},
	{regexp.MustCompile(`(?i)\.bat"`), `.bat"`},
	{regexp.MustCompile(`Workbook cannot be read: open workbook: zip: not a valid zip file|File is not a zip file`), "<not a workbook>"},
}

// normalize replaces what differs between two runs. text may contain JSON inside of JSON.
func (s *side) normalize(text string) string {
	for _, dir := range s.dirs {
		for range 4 {
			text = strings.ReplaceAll(text, dir, "<folder>")
			data, err := json.Marshal(dir)
			if err != nil {
				panic(err)
			}
			dir = strings.Trim(string(data), `"`)
		}
	}
	for _, part := range variable {
		text = part.pattern.ReplaceAllString(text, part.replacement)
	}
	return text
}
