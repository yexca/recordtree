package jobs

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yexca/recordtree/internal/domain"
)

// run runs a test in a bubble, where time passes only while every goroutine waits.
func run(t *testing.T, name string, test func(t *testing.T)) {
	t.Run(name, func(t *testing.T) { synctest.Test(t, test) })
}

func newManager(t *testing.T, maxDownloads int64) *Manager {
	t.Helper()
	manager, err := New(maxDownloads)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { manager.Shutdown(context.Background()) })
	return manager
}

func equal(t testing.TB, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\ngot  %+v\nwant %+v", what, got, want)
	}
}

func submitted(t testing.TB) func(job Job, err error) string {
	return func(job Job, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "status of a new job", job.Status, Queued)
		return job.ID
	}
}

// states returns the status of each job.
func states(t testing.TB, manager *Manager, ids ...string) []Status {
	t.Helper()
	statuses := make([]Status, len(ids))
	for i, id := range ids {
		job, err := manager.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		statuses[i] = job.Status
	}
	return statuses
}

func repeat(status Status, count int) []Status { return slices.Repeat([]Status{status}, count) }

var success = domain.DownloadExecutionResult{DownloadID: 1, RecordGroupID: 2, Status: "completed", Completed: 1, OutputDir: "out"}

// blocking is download work that waits until its channel is closed.
func blocking(finish <-chan struct{}) DownloadWork {
	return func(ctx context.Context, _ func(string)) (domain.DownloadExecutionResult, error) {
		select {
		case <-finish:
			return success, nil
		case <-ctx.Done():
			return domain.DownloadExecutionResult{}, ctx.Err()
		}
	}
}

func instantImport(context.Context, func(domain.ImportProgress)) (domain.ImportResult, error) {
	return domain.ImportResult{Status: "completed"}, nil
}

func TestOutputAndEventsAreBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := newManager(t, 2)
		finish := make(chan struct{})
		output := "é" + strings.Repeat("图", maxOutputChunk*300) + "\nfinished output\n"
		id := submitted(t)(manager.StartDownload(nil, nil, func(ctx context.Context, write func(string)) (domain.DownloadExecutionResult, error) {
			write(output)
			return blocking(finish)(ctx, write)
		}))
		synctest.Wait()

		job, err := manager.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "number of events", len(job.Events), maxEvents)
		equal(t, "first event", job.Events[0].Index, int64(2+301-maxEvents+1))
		for i, event := range job.Events {
			equal(t, "index", event.Index, job.Events[0].Index+int64(i))
		}
		runes := []rune(output)
		equal(t, "tail", job.OutputTail == string(runes[len(runes)-maxOutputTail:]), true)

		summaries := manager.List(Filter{Active: new(true)})
		equal(t, "number of jobs", len(summaries), 1)
		equal(t, "events in a list", summaries[0].Events, []Event{})
		equal(t, "tail in a list", summaries[0].OutputTail, job.OutputTail)

		close(finish)
		synctest.Wait()
		job, err = manager.Get(id)
		equal(t, "error", err, nil)
		equal(t, "last event", job.Events[len(job.Events)-1].Type, CompletedEvent)
		equal(t, "number of events", len(job.Events), maxEvents)
	})
}

func TestOldFinishedJobsAreForgotten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := newManager(t, 1)
		active := submitted(t)(manager.StartDownload(nil, nil, blocking(nil)))
		var ids []string
		for range maxFinishedJobs + 2 {
			ids = append(ids, submitted(t)(manager.StartImport("synthetic.xlsx", instantImport)))
			synctest.Wait()
		}
		equal(t, "active job", states(t, manager, active), []Status{Running})
		equal(t, "kept jobs", states(t, manager, ids[2:]...), repeat(Completed, maxFinishedJobs))
		for _, id := range append(ids[:2:2], "never-existed") {
			_, err := manager.Get(id)
			if _, ok := errors.AsType[*domain.NotFoundError](err); !ok || err.Error() != "Job not found: "+id {
				t.Errorf("got %v", err)
			}
			equal(t, "subscription", manager.Subscribe(t.Context(), id, Subscription{}), err)
		}

		equal(t, "all jobs", len(manager.List(Filter{})), maxFinishedJobs+1)
		finished := manager.List(Filter{Active: new(false)})
		equal(t, "finished jobs", len(finished), maxFinishedJobs)
		equal(t, "newest job", finished[0].ID, ids[len(ids)-1])
		equal(t, "downloads", len(manager.List(Filter{Kind: Download})), 1)
		equal(t, "active imports", manager.List(Filter{Kind: Import, Active: new(true)}), []Job{})
	})
}

func TestDownloadLimit(t *testing.T) {
	for _, limit := range []int{1, 2, 8} {
		run(t, fmt.Sprint(limit), func(t *testing.T) {
			manager := newManager(t, int64(limit))
			finish := make([]chan struct{}, limit+2)
			for i := range finish {
				finish[i] = make(chan struct{})
			}
			var ids []string
			for i := range limit {
				ids = append(ids, submitted(t)(manager.StartDownload(nil, nil, blocking(finish[i]))))
			}
			// An actor batch takes one place in the same queue.
			ids = append(ids, submitted(t)(manager.StartActorDownload(nil, nil, func(ctx context.Context, output func(string)) (domain.ActorDownloadResult, error) {
				result, err := blocking(finish[limit])(ctx, output)
				return domain.ActorDownloadResult{Results: []domain.DownloadExecutionResult{result}}, err
			})))
			ids = append(ids, submitted(t)(manager.StartDownload(nil, nil, blocking(finish[limit+1]))))
			synctest.Wait()
			equal(t, "statuses", states(t, manager, ids...), append(repeat(Running, limit), Queued, Queued))

			imported := submitted(t)(manager.StartImport("synthetic.xlsx", instantImport))
			synctest.Wait()
			equal(t, "import", states(t, manager, imported), []Status{Completed})

			close(finish[0])
			synctest.Wait()
			equal(t, "statuses", states(t, manager, ids[0], ids[limit], ids[limit+1]), []Status{Completed, Running, Queued})
			for _, channel := range finish[1:] {
				close(channel)
			}
			synctest.Wait()
			equal(t, "statuses", states(t, manager, ids...), repeat(Completed, limit+2))
		})
	}
	for _, limit := range []int64{0, -1, 9} {
		_, err := New(limit)
		if _, ok := errors.AsType[*domain.ConfigError](err); !ok {
			t.Errorf("limit %d: got %v", limit, err)
		}
	}
}

func TestDownloadLimitChangesWhileJobsWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := newManager(t, 2)
		finish := make([]chan struct{}, 10)
		ids := make([]string, 10)
		for i := range finish {
			finish[i] = make(chan struct{})
			ids[i] = submitted(t)(manager.StartDownload(nil, nil, blocking(finish[i])))
		}
		check := func(completed, running int) {
			t.Helper()
			synctest.Wait()
			want := slices.Concat(repeat(Completed, completed), repeat(Running, running), repeat(Queued, 10-completed-running))
			equal(t, "statuses", states(t, manager, ids...), want)
		}
		check(0, 2)
		equal(t, "error", manager.SetMaxDownloads(8), nil)
		check(0, 8)
		equal(t, "error", manager.SetMaxDownloads(1), nil)
		check(0, 8)
		for i := range 7 {
			close(finish[i])
			check(i+1, 7-i)
		}
		close(finish[7])
		check(8, 1)
		if manager.SetMaxDownloads(9) == nil || manager.SetMaxDownloads(0) == nil {
			t.Error("accepted a limit out of range")
		}
		close(finish[8])
		check(9, 1)
		close(finish[9])
		check(10, 0)
	})
}

func TestImportsRunOneAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := newManager(t, 1)
		var running, most atomic.Int64
		var order []string
		var ids []string
		for i := range 4 {
			path := fmt.Sprint(i)
			ids = append(ids, submitted(t)(manager.StartImport(path, func(context.Context, func(domain.ImportProgress)) (domain.ImportResult, error) {
				most.Store(max(most.Load(), running.Add(1)))
				defer running.Add(-1)
				order = append(order, path)
				time.Sleep(time.Second)
				return domain.ImportResult{}, nil
			})))
		}
		time.Sleep(time.Minute)
		equal(t, "statuses", states(t, manager, ids...), repeat(Completed, 4))
		equal(t, "imports at once", most.Load(), int64(1))
		equal(t, "order", order, []string{"0", "1", "2", "3"})
	})
}

func TestFailedJobReleasesItsPlace(t *testing.T) {
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler)) // The panic below is logged.
	defer slog.SetDefault(logger)
	synctest.Test(t, func(t *testing.T) {
		manager := newManager(t, 1)
		fail := submitted(t)(manager.StartDownload(nil, nil, func(context.Context, func(string)) (domain.DownloadExecutionResult, error) {
			return domain.DownloadExecutionResult{}, errors.New("Synthetic download failure.")
		}))
		panics := submitted(t)(manager.StartActorDownload(nil, nil, func(context.Context, func(string)) (domain.ActorDownloadResult, error) {
			panic("synthetic panic")
		}))
		last := submitted(t)(manager.StartDownload(nil, nil, blocking(nil)))
		synctest.Wait()
		equal(t, "statuses", states(t, manager, fail, panics, last), []Status{Failed, Failed, Running})
		for id, want := range map[string]string{fail: "Synthetic download failure.", panics: "internal error: synthetic panic"} {
			job, err := manager.Get(id)
			equal(t, "error", err, nil)
			equal(t, "message", *job.Error, want)
			equal(t, "result", job.Result, nil)
		}
	})
}

// TestJobJSON holds the JSON to the one Python writes. The comparison with the Python code itself
// is in internal/transfer.
func TestJobJSON(t *testing.T) {
	variable := regexp.MustCompile(`[0-9a-f]{32}|\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{6}\+00:00`)
	synctest.Test(t, func(t *testing.T) {
		manager := newManager(t, 1)
		check := func(id, want string) {
			t.Helper()
			synctest.Wait()
			job, err := manager.Get(id)
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(job)
			if err != nil {
				t.Fatal(err)
			}
			got := variable.ReplaceAllString(string(data), "*")
			equal(t, "JSON", got, strings.NewReplacer("\n", "", "\t", "").Replace(want))
		}

		imported := submitted(t)(manager.StartImport("a.xlsx", func(_ context.Context, progress func(domain.ImportProgress)) (domain.ImportResult, error) {
			progress(domain.ImportProgress{SourcePath: "a.xlsx", CompletedRows: 1, TotalRows: new(int64(2)), Phase: "Reading"})
			return domain.ImportResult{}, errors.New("bad workbook")
		}))
		check(imported, `{"id":"*","kind":"import","status":"failed","created_at":"*","started_at":"*","finished_at":"*",
			"progress":{"phase":"Reading","source_path":"a.xlsx","completed_rows":1,"total_rows":2},
			"target":{"source_path":"a.xlsx"},"options":{},"events":[
			{"index":1,"type":"queued","created_at":"*","data":{"source_path":"a.xlsx"}},
			{"index":2,"type":"running","created_at":"*","data":{}},
			{"index":3,"type":"progress","created_at":"*","data":{"phase":"Reading","source_path":"a.xlsx","completed_rows":1,"total_rows":2}},
			{"index":4,"type":"failed","created_at":"*","data":{"error":"bad workbook"}}],
			"output_tail":"","result":null,"error":"bad workbook"}`)

		refused := submitted(t)(manager.StartImport("a.xlsx", func(context.Context, func(domain.ImportProgress)) (domain.ImportResult, error) {
			return domain.ImportResult{}, fmt.Errorf("import: %w", &domain.LargeRemovalError{Removed: 3, Active: 4})
		}))
		synctest.Wait()
		job, err := manager.Get(refused)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "removal", job.LargeRemoval, &LargeRemoval{Removed: 3, Active: 4})
		last, err := json.Marshal(job.Events[len(job.Events)-1].Data)
		if err != nil || !strings.HasSuffix(string(last), `,"large_removal":{"removed":3,"active":4}}`) {
			t.Errorf("last event is %s, %v", last, err)
		}

		target, options := map[string]string{"record_id_or_key": "1"}, map[string]bool{"include_par2": true}
		const result = `{"download_id":1,"record_group_id":2,"status":"completed","completed":1,"failed":0,"output_dir":"out","message":null}`
		downloaded := submitted(t)(manager.StartDownload(target, options, func(_ context.Context, output func(string)) (domain.DownloadExecutionResult, error) {
			output("100%\n")
			return success, nil
		}))
		check(downloaded, `{"id":"*","kind":"download","status":"completed","created_at":"*","started_at":"*","finished_at":"*",
			"progress":null,"target":{"record_id_or_key":"1"},"options":{"include_par2":true},"events":[
			{"index":1,"type":"queued","created_at":"*","data":{"target":{"record_id_or_key":"1"},"options":{"include_par2":true}}},
			{"index":2,"type":"running","created_at":"*","data":{}},
			{"index":3,"type":"output","created_at":"*","data":{"chunk":"100%\n"}},
			{"index":4,"type":"completed","created_at":"*","data":{"result":`+result+`}}],
			"output_tail":"100%\n","result":`+result+`,"error":null}`)

		// A download that did not complete fails its job, with the message of the download if any.
		for _, test := range []struct{ status, message, want string }{
			{"blocked", "MEGA is not logged in.", "MEGA is not logged in."},
			{"interrupted", "", "Download ended with status: interrupted"},
			{"failed", "", "Download ended with status: failed"},
			{"cancelled", "Cancelled by user.", "Cancelled by user."},
		} {
			failed := domain.DownloadExecutionResult{Status: test.status}
			if test.message != "" {
				failed.Message = &test.message
			}
			record := submitted(t)(manager.StartDownload(nil, nil, func(context.Context, func(string)) (domain.DownloadExecutionResult, error) {
				return failed, nil
			}))
			actor := submitted(t)(manager.StartActorDownload(nil, nil, func(context.Context, func(string)) (domain.ActorDownloadResult, error) {
				return domain.ActorDownloadResult{Results: []domain.DownloadExecutionResult{success, failed}}, nil
			}))
			synctest.Wait()
			for id, want := range map[string]string{record: test.want, actor: "Download ended with status: failed"} {
				job, err := manager.Get(id)
				if err != nil {
					t.Fatal(err)
				}
				equal(t, "status", job.Status, Failed)
				equal(t, "error", *job.Error, want)
				last, err := json.Marshal(job.Events[len(job.Events)-1].Data)
				if err != nil || !strings.HasPrefix(string(last), `{"error":"`+want+`","result":{`) || job.Result == nil {
					t.Errorf("last event is %s, %v", last, err)
				}
			}
		}
	})
}

func TestShutdown(t *testing.T) {
	run(t, "cancels running jobs and fails waiting ones", func(t *testing.T) {
		manager := newManager(t, 1)
		cancelled := submitted(t)(manager.StartDownload(nil, nil, blocking(nil)))
		interrupted := submitted(t)(manager.StartImport("a.xlsx", func(ctx context.Context, _ func(domain.ImportProgress)) (domain.ImportResult, error) {
			<-ctx.Done()
			time.Sleep(time.Second) // Cleans up.
			return domain.ImportResult{}, nil
		}))
		waiting := submitted(t)(manager.StartDownload(nil, nil, func(context.Context, func(string)) (domain.DownloadExecutionResult, error) {
			t.Error("a waiting job ran")
			return success, nil
		}))
		synctest.Wait()
		equal(t, "error", manager.Shutdown(t.Context()), nil)
		equal(t, "statuses", states(t, manager, cancelled, interrupted, waiting), []Status{Failed, Completed, Failed})
		for _, id := range []string{cancelled, waiting} {
			job, err := manager.Get(id)
			equal(t, "error", err, nil)
			equal(t, "message", *job.Error, "RecordTree is shutting down")
		}
		if _, err := manager.StartImport("a.xlsx", instantImport); err != ErrShutdown {
			t.Errorf("got %v", err)
		}
		if _, err := manager.StartDownload(nil, nil, blocking(nil)); err != ErrShutdown {
			t.Errorf("got %v", err)
		}
		equal(t, "raising the limit", manager.SetMaxDownloads(8), nil)
		equal(t, "second shutdown", manager.Shutdown(t.Context()), nil)
	})
	run(t, "waits until the deadline", func(t *testing.T) {
		manager := newManager(t, 1)
		submitted(t)(manager.StartImport("a.xlsx", func(context.Context, func(domain.ImportProgress)) (domain.ImportResult, error) {
			time.Sleep(time.Minute) // Ignores its context.
			return domain.ImportResult{}, nil
		}))
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		start := time.Now()
		equal(t, "error", manager.Shutdown(ctx), context.DeadlineExceeded)
		equal(t, "waited", time.Since(start), 10*time.Second)
	})
}

func TestSubscription(t *testing.T) {
	type write struct {
		output func(string)
		finish chan struct{}
	}
	start := func(t *testing.T) (manager *Manager, id string, w write) {
		manager = newManager(t, 1)
		w.finish = make(chan struct{})
		id = submitted(t)(manager.StartDownload(nil, nil, func(ctx context.Context, output func(string)) (domain.DownloadExecutionResult, error) {
			w.output = output
			return blocking(w.finish)(ctx, output)
		}))
		synctest.Wait()
		return manager, id, w
	}

	run(t, "sends events until the job is finished", func(t *testing.T) {
		manager, id, w := start(t)
		var got []string
		var keepalives atomic.Int64
		finished := make(chan error, 1)
		go func() {
			finished <- manager.Subscribe(t.Context(), id, Subscription{
				Send: func(events []Event) error {
					for _, event := range events {
						got = append(got, fmt.Sprint(event.Index, " ", event.Type))
					}
					return nil
				},
				Keepalive: func() error { keepalives.Add(1); return nil },
			})
		}()
		synctest.Wait()
		equal(t, "events", got, []string{"1 queued", "2 running"})
		time.Sleep(DefaultInterval - time.Second)
		w.output("a")
		time.Sleep(DefaultInterval - time.Second)
		equal(t, "keepalives between events", keepalives.Load(), int64(0))
		time.Sleep(2 * DefaultInterval)
		synctest.Wait()
		equal(t, "keepalives", keepalives.Load(), int64(2))
		close(w.finish)
		equal(t, "error", <-finished, nil)
		equal(t, "events", got, []string{"1 queued", "2 running", "3 output", "4 completed"})
		// A finished job is replayed at once.
		var rest []Event
		equal(t, "error", manager.Subscribe(t.Context(), id, Subscription{After: 3, Send: func(events []Event) error {
			rest = append(rest, events...)
			return nil
		}}), nil)
		equal(t, "rest", []any{len(rest), rest[0].Type}, []any{1, CompletedEvent})
		equal(t, "after the end", manager.Subscribe(t.Context(), id, Subscription{After: 4}), nil)
	})
	run(t, "ends with its context or an error", func(t *testing.T) {
		manager, id, _ := start(t)
		ctx, cancel := context.WithCancel(t.Context())
		finished := make(chan error, 1)
		go func() { finished <- manager.Subscribe(ctx, id, Subscription{After: 2}) }()
		time.Sleep(time.Hour)
		cancel()
		equal(t, "error", <-finished, context.Canceled)

		gone := errors.New("client is gone")
		fail := func() error { return gone }
		equal(t, "send", manager.Subscribe(t.Context(), id, Subscription{Send: func([]Event) error { return gone }}), gone)
		equal(t, "keepalive", manager.Subscribe(t.Context(), id, Subscription{After: 2, Keepalive: fail, Interval: time.Second}), gone)
	})
	run(t, "skips events that are not kept", func(t *testing.T) {
		manager, id, w := start(t)
		for range maxEvents * 2 {
			w.output("x")
		}
		close(w.finish)
		synctest.Wait()
		var indexes []int64
		equal(t, "error", manager.Subscribe(t.Context(), id, Subscription{After: -5, Send: func(events []Event) error {
			for _, event := range events {
				indexes = append(indexes, event.Index)
			}
			return nil
		}}), nil)
		equal(t, "events", []int64{int64(len(indexes)), indexes[0]}, []int64{maxEvents, maxEvents*2 + 3 - maxEvents + 1})
	})
	run(t, "outlives a forgotten job", func(t *testing.T) {
		manager, id, w := start(t)
		var last EventType
		finished := make(chan error, 1)
		release := make(chan struct{})
		go func() {
			finished <- manager.Subscribe(t.Context(), id, Subscription{After: 2, Send: func(events []Event) error {
				<-release
				last = events[len(events)-1].Type
				return nil
			}})
		}()
		w.output("x")
		synctest.Wait()
		close(w.finish)
		synctest.Wait()
		for range maxFinishedJobs {
			submitted(t)(manager.StartImport("a.xlsx", instantImport))
			synctest.Wait()
		}
		if _, err := manager.Get(id); err == nil {
			t.Error("the job is not forgotten")
		}
		close(release)
		equal(t, "error", <-finished, nil)
		equal(t, "last event", last, CompletedEvent)
	})
}

// TestConcurrentUse gives the race detector real threads: submissions, limit changes, queries, and
// subscriptions all at once.
func TestConcurrentUse(t *testing.T) {
	const count = 200
	manager := newManager(t, 1)
	var running, most atomic.Int64
	var started []int
	var mutex sync.Mutex
	stop := make(chan struct{})
	var helpers sync.WaitGroup
	helpers.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				if err := manager.SetMaxDownloads(1 + rand.Int64N(8)); err != nil {
					t.Error(err)
				}
				manager.List(Filter{Kind: Download})
			}
		}
	})
	var subscriptions sync.WaitGroup
	for i := range count {
		id := submitted(t)(manager.StartDownload(nil, nil, func(_ context.Context, output func(string)) (domain.DownloadExecutionResult, error) {
			now := running.Add(1)
			defer running.Add(-1)
			mutex.Lock()
			most.Store(max(most.Load(), now))
			started = append(started, i)
			mutex.Unlock()
			for range 5 {
				output("line\n")
				time.Sleep(time.Duration(rand.IntN(200)) * time.Microsecond)
			}
			return success, nil
		}))
		subscriptions.Go(func() {
			var last Event
			err := manager.Subscribe(t.Context(), id, Subscription{Send: func(events []Event) error {
				for _, event := range events {
					if event.Index != last.Index+1 {
						t.Errorf("event %d after %d", event.Index, last.Index)
					}
					last = event
				}
				return nil
			}})
			if _, forgotten := errors.AsType[*domain.NotFoundError](err); !forgotten && (err != nil || last.Type != CompletedEvent) {
				t.Errorf("subscription ended after %q: %v", last.Type, err)
			}
		})
	}
	subscriptions.Wait()
	close(stop)
	helpers.Wait()
	if err := manager.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(started) != count || most.Load() > 8 {
		t.Errorf("%d jobs ran, up to %d at once", len(started), most.Load())
	}
	// Up to 8 goroutines can swap places between their admission and their first statement.
	for position, i := range started {
		if i-position > 8 || position-i > 8 {
			t.Errorf("job %d ran at position %d", i, position)
		}
	}
}
