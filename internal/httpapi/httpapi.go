// Package httpapi serves the WebUI and the JSON API behind it.
package httpapi

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yexca/recordtree/internal/app"
	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/jobs"
)

// server answers requests.
type server struct {
	app   *app.App
	jobs  *jobs.Manager
	webUI fs.FS // The built frontend, or nil.
	mux   *http.ServeMux
}

// New returns the handler for the API and the WebUI. webUI holds the built frontend and may be nil.
//
// The API has no login, so any web page that the user visits could send it requests. The handler
// refuses the ones that change something and come from another origin.
func New(service *app.App, manager *jobs.Manager, webUI fs.FS) http.Handler {
	protection := http.NewCrossOriginProtection()
	protection.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusForbidden, failure{"RecordTree does not accept changes from other websites.", "CrossOriginError"})
	}))
	return protection.Handler(newServer(service, manager, webUI).mux)
}

func newServer(service *app.App, manager *jobs.Manager, webUI fs.FS) *server {
	s := &server{app: service, jobs: manager, webUI: webUI, mux: http.NewServeMux()}
	s.addRoutes()
	return s
}

// action does what a request asks for and returns the value to send as JSON.
type action func(ctx context.Context) (any, error)

// handle adds a route. prepare reads the parameters and returns the action, which runs only when
// all of them are valid.
func (s *server) handle(pattern string, prepare func(in *input) action) {
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		in := newInput(r)
		run := prepare(in)
		if err := in.err(); err != nil {
			writeError(w, r, err)
			return
		}
		result, err := run(r.Context())
		if err != nil {
			writeError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
}

// act adds a route without parameters.
func (s *server) act(pattern string, run action) {
	s.handle(pattern, func(*input) action { return run })
}

// startedJob is the answer to a request that starts a job.
type startedJob struct {
	JobID  string      `json:"job_id"`
	Status jobs.Status `json:"status"`
}

func started(job jobs.Job, err error) (any, error) {
	return startedJob{job.ID, job.Status}, err
}

// applyDownloadLimit makes a change of the configuration file by hand count for the next download.
func (s *server) applyDownloadLimit() error {
	limit, err := s.app.DownloadConcurrency()
	if err != nil {
		return err
	}
	return s.jobs.SetMaxDownloads(limit)
}

func (s *server) startDownload(request app.DownloadRequest) (any, error) {
	return started(s.jobs.StartDownload(request.Target(), request.Options(),
		func(ctx context.Context, output func(string)) (domain.DownloadExecutionResult, error) {
			return s.app.Download(ctx, request, app.DownloadHooks{Output: output})
		}))
}

func (s *server) startActorDownload(request app.ActorDownloadRequest) (any, error) {
	return started(s.jobs.StartActorDownload(request.Target(), request.Options(),
		func(ctx context.Context, output func(string)) (domain.ActorDownloadResult, error) {
			return s.app.DownloadActor(ctx, request, app.DownloadHooks{Output: output})
		}))
}

// createImport saves the uploaded workbook and starts a job that imports it.
func (s *server) createImport(w http.ResponseWriter, r *http.Request) {
	// A browser reads the answer after it has sent everything, also when the file is refused.
	defer io.Copy(io.Discard, r.Body)
	path, err := s.receiveUpload(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	job, err := s.startImport(path, false)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *server) startImport(path string, allowLargeRemoval bool) (any, error) {
	return started(s.jobs.StartImport(path, func(ctx context.Context, progress func(domain.ImportProgress)) (domain.ImportResult, error) {
		return s.app.Import(ctx, path, app.ImportOptions{AllowLargeRemoval: allowLargeRemoval, Progress: progress})
	}))
}

// allowRemoval starts a job that imports the workbook of a refused import with the removal allowed.
func (s *server) allowRemoval(id string) (any, error) {
	refused, err := s.jobs.Get(id)
	if err != nil {
		return nil, err
	}
	target, ok := refused.Target.(jobs.ImportTarget)
	if !ok || refused.LargeRemoval == nil {
		return nil, &domain.ValidationError{Message: "This job is not an import that was refused because of the records it would remove."}
	}
	return s.startImport(target.SourcePath, true)
}

// receiveUpload writes the form field "file" to the upload folder while it arrives and returns the
// path.
func (s *server) receiveUpload(r *http.Request) (string, error) {
	parts, err := r.MultipartReader()
	if errors.Is(err, http.ErrNotMultipart) {
		return "", &invalidInput{"file is required."}
	}
	if err != nil {
		return "", invalidForm(err)
	}
	for {
		part, err := parts.NextPart()
		if err == io.EOF {
			return "", &invalidInput{"file is required."}
		}
		if err != nil {
			return "", invalidForm(err)
		}
		if part.FormName() != "file" {
			continue
		}
		_, disposition, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		name, isFile := disposition["filename"]
		if err != nil || !isFile {
			return "", &invalidInput{"file must be a file."}
		}
		return s.app.SaveUpload(name, part)
	}
}

func invalidForm(err error) error {
	return &domain.ValidationError{Message: "The uploaded form is not valid.", Err: err}
}

// streamEvents sends the events of a job as server-sent events until the job is finished.
func (s *server) streamEvents(w http.ResponseWriter, r *http.Request) {
	in := newInput(r)
	id := in.request.PathValue("job_id")
	after := withDefault(in.query, "after", integer, 0)
	err := in.err()
	if err == nil {
		_, err = s.jobs.Get(id)
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	flush := http.NewResponseController(w).Flush
	flush()
	// The error is that of a browser that closed the connection.
	_ = s.jobs.Subscribe(r.Context(), id, jobs.Subscription{
		After: after,
		Send: func(events []jobs.Event) error {
			for _, event := range events {
				data, err := json.Marshal(event, jsontext.AllowInvalidUTF8(true))
				if err != nil {
					return err
				}
				if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", event.Index, event.Type, data); err != nil {
					return err
				}
			}
			return flush()
		},
		Keepalive: func() error {
			if _, err := fmt.Fprintf(w, ": keepalive %d\n\n", time.Now().Unix()); err != nil {
				return err
			}
			return flush()
		},
	})
}

// downloadBackup sends a backup file. A browser can resume the transfer.
func (s *server) downloadBackup(w http.ResponseWriter, r *http.Request) {
	path, err := s.app.BackupPath(r.PathValue("filename"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	file, err := os.Open(path)
	if err != nil {
		writeError(w, r, err)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		writeError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.sqlite3")
	w.Header().Set("Content-Disposition", attachment(filepath.Base(path)))
	w.Header().Set("ETag", fmt.Sprintf(`"%x-%x"`, info.ModTime().UnixNano(), info.Size()))
	http.ServeContent(w, r, "", info.ModTime(), file)
}

// attachment tells the browser to save the answer as a file.
func attachment(name string) string {
	if escaped := url.PathEscape(name); escaped != name {
		return "attachment; filename*=utf-8''" + escaped
	}
	return fmt.Sprintf(`attachment; filename="%s"`, name)
}

// everythingElse serves the WebUI and answers requests that no route of the API takes.
func (s *server) everythingElse(w http.ResponseWriter, r *http.Request) {
	allowed := s.allowedMethods(r)
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	isFile := s.webUI != nil && allowed == nil && isRegular(s.webUI, name)
	if isFile {
		allowed = []string{http.MethodGet, http.MethodHead}
	}
	switch {
	case allowed == nil:
		writeJSON(w, http.StatusNotFound, failure{Detail: "Not Found"})
	case !isFile || !slices.Contains(allowed, r.Method):
		w.Header().Set("Allow", strings.Join(allowed, ", "))
		writeJSON(w, http.StatusMethodNotAllowed, failure{Detail: "Method Not Allowed"})
	default:
		// The build names each asset by its content, while index.html changes with a new release.
		w.Header().Set("Cache-Control", "no-cache")
		if strings.HasPrefix(name, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		http.ServeFileFS(w, r, s.webUI, name)
	}
}

// allowedMethods returns the methods with which the API has a route for the path of a request.
func (s *server) allowedMethods(r *http.Request) []string {
	var methods []string
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
		other := *r
		other.Method = method
		if _, pattern := s.mux.Handler(&other); pattern != "/" {
			methods = append(methods, method)
		}
	}
	return methods
}

func isRegular(files fs.FS, name string) bool {
	info, err := fs.Stat(files, name)
	return err == nil && info.Mode().IsRegular()
}
