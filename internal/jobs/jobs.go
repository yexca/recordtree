// Package jobs runs imports and downloads in the background and keeps their state for the API.
//
// Downloads start in the order of submission while fewer than the limit are running. Imports have
// a queue of their own and run one at a time. The work of a job is a function, so this package
// knows neither the importer nor the downloader.
package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
)

const (
	maxEvents       = 256       // Kept per job.
	maxOutputTail   = 16 * 1024 // Characters of live output kept per job.
	maxOutputChunk  = 4096      // Characters per output event.
	maxFinishedJobs = 32
)

// Kind tells what a job does.
type Kind string

const (
	Import   Kind = "import"
	Download Kind = "download"
)

// Status is the state of a job.
type Status string

const (
	Queued    Status = "queued"
	Running   Status = "running"
	Completed Status = "completed"
	Failed    Status = "failed"
)

// Active reports whether a job in this state is not finished.
func (s Status) Active() bool { return s == Queued || s == Running }

// Job is the state of a job at one moment. Its JSON is the one of the API.
type Job struct {
	ID         string  `json:"id"`
	Kind       Kind    `json:"kind"`
	Status     Status  `json:"status"`
	CreatedAt  string  `json:"created_at"`
	StartedAt  *string `json:"started_at"`
	FinishedAt *string `json:"finished_at"`
	Progress   any     `json:"progress"` // Data of the newest progress event of an import.
	Target     any     `json:"target"`
	Options    any     `json:"options"`
	Events     []Event `json:"events"` // The newest events. List leaves them out.
	OutputTail string  `json:"output_tail"`
	Result     any     `json:"result"` // What the work returned.
	Error      *string `json:"error"`
	// LargeRemoval is set when an import was refused because of what it would remove.
	LargeRemoval *LargeRemoval `json:"large_removal,omitzero"`
}

// LargeRemoval tells how many of the active records an import would remove.
type LargeRemoval struct {
	Removed int64 `json:"removed"`
	Active  int64 `json:"active"`
}

// ImportTarget is the Target of an import.
type ImportTarget struct {
	SourcePath string `json:"source_path"`
}

// Event is something that happened to a job.
type Event struct {
	Index     int64     `json:"index"` // Counts the events of the job from 1.
	Type      EventType `json:"type"`
	CreatedAt string    `json:"created_at"`
	Data      any       `json:"data"`
}

// EventType tells what happened. A completed or failed event is the last one of its job.
type EventType string

const (
	QueuedEvent    EventType = "queued"
	RunningEvent   EventType = "running"
	ProgressEvent  EventType = "progress"
	OutputEvent    EventType = "output"
	CompletedEvent EventType = "completed"
	FailedEvent    EventType = "failed"
)

// The work of each kind of job. It must return soon after ctx ends. progress and output record
// events of the job.
type (
	ImportWork        func(ctx context.Context, progress func(domain.ImportProgress)) (domain.ImportResult, error)
	DownloadWork      func(ctx context.Context, output func(chunk string)) (domain.DownloadExecutionResult, error)
	ActorDownloadWork func(ctx context.Context, output func(chunk string)) (domain.ActorDownloadResult, error)
)

// ErrShutdown means that a manager accepts no more jobs.
var ErrShutdown = errors.New("RecordTree is shutting down")

// Manager runs jobs. It is safe for concurrent use.
type Manager struct {
	context context.Context // Ends the work of all jobs.
	cancel  context.CancelFunc
	workers sync.WaitGroup

	mutex     sync.Mutex
	closed    bool
	jobs      []*job // In the order of submission.
	finished  []*job // In the order of completion.
	imports   queue
	downloads queue
}

// job is a job with what the manager needs to run it. Manager.mutex guards it.
type job struct {
	Job
	lastEvent int64
	changed   chan struct{} // Closed at the next event; nil while nobody waits.
	work      func(ctx context.Context) (outcome, error)
}

// outcome is what the work of a job returned.
type outcome struct {
	result any
	failed bool
	reason string // Why it failed.
}

// queue starts jobs in order while fewer than limit are running.
type queue struct {
	limit   int64
	running int64
	waiting []*job
}

// New returns a manager that runs up to maxDownloads downloads at once. The number is limited like
// the setting it comes from.
func New(maxDownloads int64) (*Manager, error) {
	if err := config.ValidateMaxConcurrentDownloads(maxDownloads); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{context: ctx, cancel: cancel, imports: queue{limit: 1}, downloads: queue{limit: maxDownloads}}, nil
}

// SetMaxDownloads changes how many downloads run at once. A higher number starts waiting jobs, and
// a lower one lets the running jobs finish.
func (m *Manager) SetMaxDownloads(maxDownloads int64) error {
	if err := config.ValidateMaxConcurrentDownloads(maxDownloads); err != nil {
		return err
	}
	m.mutex.Lock()
	defer m.mutex.Unlock()
	m.downloads.limit = maxDownloads
	m.admit(&m.downloads)
	return nil
}

// StartImport queues the import of a file. After Shutdown it returns ErrShutdown, like the other
// Start methods.
func (m *Manager) StartImport(sourcePath string, work ImportWork) (Job, error) {
	target := ImportTarget{sourcePath}
	j := &job{Job: Job{Kind: Import, Target: target, Options: struct{}{}}}
	j.work = func(ctx context.Context) (outcome, error) {
		result, err := work(ctx, func(progress domain.ImportProgress) { m.recordProgress(j, progress) })
		return outcome{result: result}, err
	}
	return m.start(&m.imports, j, target)
}

// StartDownload queues the download of a record. target and options describe the request in the
// API, and work carries it out.
func (m *Manager) StartDownload(target, options any, work DownloadWork) (Job, error) {
	return m.startDownload(target, options, func(ctx context.Context, output func(string)) (outcome, error) {
		result, err := work(ctx, output)
		return downloadOutcome(result, result.Status, result.Message), err
	})
}

// StartActorDownload queues the download of several records of an actor as one job.
func (m *Manager) StartActorDownload(target, options any, work ActorDownloadWork) (Job, error) {
	return m.startDownload(target, options, func(ctx context.Context, output func(string)) (outcome, error) {
		result, err := work(ctx, output)
		status := string(Completed)
		if slices.ContainsFunc(result.Results, func(download domain.DownloadExecutionResult) bool { return unsuccessful(download.Status) }) {
			status = string(Failed)
		}
		return downloadOutcome(result, status, result.Message), err
	})
}

func (m *Manager) startDownload(target, options any, work func(context.Context, func(string)) (outcome, error)) (Job, error) {
	j := &job{Job: Job{Kind: Download, Target: target, Options: options}}
	j.work = func(ctx context.Context) (outcome, error) {
		return work(ctx, func(chunk string) { m.recordOutput(j, chunk) })
	}
	return m.start(&m.downloads, j, struct {
		Target  any `json:"target"`
		Options any `json:"options"`
	}{target, options})
}

// downloadOutcome fails the job of a download that did not complete.
func downloadOutcome(result any, status string, message *string) outcome {
	if !unsuccessful(status) {
		return outcome{result: result}
	}
	if message == nil || *message == "" {
		message = new("Download ended with status: " + status)
	}
	return outcome{result: result, failed: true, reason: *message}
}

func unsuccessful(downloadStatus string) bool {
	return slices.Contains([]string{"blocked", "failed", "cancelled", "interrupted"}, downloadStatus)
}

// start queues a job and returns its first state.
func (m *Manager) start(queue *queue, j *job, description any) (Job, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	if m.closed {
		return Job{}, ErrShutdown
	}
	var id [16]byte
	rand.Read(id[:])
	j.ID, j.Status, j.CreatedAt = hex.EncodeToString(id[:]), Queued, now()
	j.record(QueuedEvent, description)
	m.jobs = append(m.jobs, j)
	queue.waiting = append(queue.waiting, j)
	state := j.snapshot()
	m.admit(queue)
	return state, nil
}

// admit starts the jobs that a queue has room for. The caller holds the mutex.
func (m *Manager) admit(queue *queue) {
	for !m.closed && queue.running < queue.limit && len(queue.waiting) > 0 {
		next := queue.waiting[0]
		queue.waiting = slices.Delete(queue.waiting, 0, 1)
		queue.running++
		next.Status, next.StartedAt = Running, new(now())
		next.record(RunningEvent, struct{}{})
		m.workers.Go(func() {
			result, err := runWork(m.context, next)
			m.mutex.Lock()
			defer m.mutex.Unlock()
			m.finish(next, result, err)
			queue.running--
			m.admit(queue)
		})
	}
}

// runWork runs the work of a job. A panic fails only this job, so the others go on.
func runWork(ctx context.Context, j *job) (result outcome, err error) {
	defer func() {
		if value := recover(); value != nil {
			slog.Error("job panicked", "job", j.ID, "panic", value, "stack", string(debug.Stack()))
			err = fmt.Errorf("internal error: %v", value)
		}
	}()
	return j.work(ctx)
}

// finish records the end of a job and forgets the oldest finished ones. The caller holds the mutex.
func (m *Manager) finish(j *job, result outcome, err error) {
	j.FinishedAt = new(now())
	switch {
	case err != nil:
		j.Status, j.Error = Failed, new(err.Error())
		if m.closed && errors.Is(err, context.Canceled) {
			j.Error = new(ErrShutdown.Error())
		}
		if refused, ok := errors.AsType[*domain.LargeRemovalError](err); ok {
			j.LargeRemoval = &LargeRemoval{Removed: refused.Removed, Active: refused.Active}
		}
		j.record(FailedEvent, struct {
			Error        string        `json:"error"`
			LargeRemoval *LargeRemoval `json:"large_removal,omitzero"`
		}{*j.Error, j.LargeRemoval})
	case result.failed:
		j.Status, j.Error, j.Result = Failed, &result.reason, result.result
		j.record(FailedEvent, struct {
			Error  string `json:"error"`
			Result any    `json:"result"`
		}{result.reason, result.result})
	default:
		j.Status, j.Result = Completed, result.result
		j.record(CompletedEvent, struct {
			Result any `json:"result"`
		}{result.result})
	}
	j.work = nil
	m.finished = append(m.finished, j)
	if len(m.finished) > maxFinishedJobs {
		oldest := m.finished[0]
		m.finished = slices.Delete(m.finished, 0, 1)
		m.jobs = slices.DeleteFunc(m.jobs, func(other *job) bool { return other == oldest })
	}
}

// Shutdown accepts no more jobs, fails the waiting ones, ends the context of the running ones, and
// waits for these until ctx ends. It returns nil when no work is running any more.
func (m *Manager) Shutdown(ctx context.Context) error {
	m.mutex.Lock()
	m.closed = true
	for _, queue := range []*queue{&m.imports, &m.downloads} {
		for _, waiting := range queue.waiting {
			m.finish(waiting, outcome{}, ErrShutdown)
		}
		queue.waiting = nil
	}
	m.mutex.Unlock()
	m.cancel()

	done := make(chan struct{})
	go func() {
		m.workers.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Get returns a job with its events. A job that never existed or is forgotten is a NotFoundError.
func (m *Manager) Get(id string) (Job, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	j, err := m.find(id)
	if err != nil {
		return Job{}, err
	}
	return j.snapshot(), nil
}

func (m *Manager) find(id string) (*job, error) {
	for _, j := range m.jobs {
		if j.ID == id {
			return j, nil
		}
	}
	return nil, &domain.NotFoundError{Message: "Job not found: " + id}
}

// Filter selects jobs. Zero values do not filter.
type Filter struct {
	Kind   Kind
	Active *bool // Whether the job is waiting or running.
}

// List returns the matching jobs from new to old without their events.
func (m *Manager) List(filter Filter) []Job {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	jobs := []Job{}
	for _, j := range slices.Backward(m.jobs) {
		if (filter.Kind == "" || filter.Kind == j.Kind) && (filter.Active == nil || *filter.Active == j.Status.Active()) {
			summary := j.Job
			summary.Events = []Event{}
			jobs = append(jobs, summary)
		}
	}
	return jobs
}

// Subscription receives the events of a job. An error of a function ends the subscription.
type Subscription struct {
	After int64 // Skips the events up to this index.
	// Send gets the new events in order, at least one per call.
	Send func(events []Event) error
	// Keepalive runs each time that nothing happened for an interval. It may be nil.
	Keepalive func() error
	Interval  time.Duration // DefaultInterval when it is 0.
}

// DefaultInterval is the time between two calls of Subscription.Keepalive.
const DefaultInterval = 15 * time.Second

// Subscribe passes on the events of a job until the job is finished, a function returns an error,
// or ctx ends. It returns nil after the last event. A subscriber that is too slow misses events
// that the job does not keep any more.
func (m *Manager) Subscribe(ctx context.Context, id string, subscription Subscription) error {
	m.mutex.Lock()
	j, err := m.find(id)
	m.mutex.Unlock()
	if err != nil {
		return err
	}
	interval := subscription.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	after := max(subscription.After, 0)
	for {
		m.mutex.Lock()
		events := slices.Clone(j.after(after))
		active := j.Status.Active()
		if j.changed == nil {
			j.changed = make(chan struct{})
		}
		changed := j.changed
		m.mutex.Unlock()

		if len(events) > 0 {
			if err := subscription.Send(events); err != nil {
				return err
			}
			after = events[len(events)-1].Index
		}
		if !active {
			return nil
		}
		if err := wait(ctx, changed, interval, subscription.Keepalive); err != nil {
			return err
		}
	}
}

// wait returns when changed is closed and calls keepalive after each interval until then.
func wait(ctx context.Context, changed <-chan struct{}, interval time.Duration, keepalive func() error) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
			return nil
		case <-ticker.C:
			if keepalive == nil {
				continue
			}
			if err := keepalive(); err != nil {
				return err
			}
		}
	}
}

func (m *Manager) recordProgress(j *job, progress domain.ImportProgress) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	data := struct {
		Phase         string `json:"phase"`
		SourcePath    string `json:"source_path"`
		CompletedRows int64  `json:"completed_rows"`
		TotalRows     *int64 `json:"total_rows"`
	}{progress.Phase, progress.SourcePath, progress.CompletedRows, progress.TotalRows}
	j.Progress = data
	j.record(ProgressEvent, data)
}

func (m *Manager) recordOutput(j *job, output string) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	for chunk := range slices.Chunk([]rune(output), maxOutputChunk) {
		j.record(OutputEvent, struct {
			Chunk string `json:"chunk"`
		}{string(chunk)})
	}
	tail := []rune(j.OutputTail + output)
	j.OutputTail = string(tail[max(0, len(tail)-maxOutputTail):])
}

// record adds an event and wakes the subscribers. The caller holds the mutex of the manager.
func (j *job) record(event EventType, data any) {
	j.lastEvent++
	if len(j.Events) == maxEvents {
		j.Events = slices.Delete(j.Events, 0, 1)
	}
	j.Events = append(j.Events, Event{Index: j.lastEvent, Type: event, CreatedAt: now(), Data: data})
	if j.changed != nil {
		close(j.changed)
		j.changed = nil
	}
}

// after returns the kept events with a higher index.
func (j *job) after(index int64) []Event {
	kept := int64(len(j.Events))
	missing := min(max(j.lastEvent-index, 0), kept)
	return j.Events[kept-missing:]
}

func (j *job) snapshot() Job {
	state := j.Job
	state.Events = slices.Clone(j.Events)
	return state
}

// now returns the time in the form of Python's datetime.isoformat.
func now() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000000-07:00") }
