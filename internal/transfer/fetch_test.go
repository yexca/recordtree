package transfer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/jobs"
	"github.com/yexca/recordtree/internal/mega"
	"github.com/yexca/recordtree/internal/mega/megatest"
)

// files returns the content of the files below a folder by path with "/".
func files(t testing.TB, folder string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() && !strings.HasPrefix(entry.Name(), folderPrefix) {
			return err
		}
		name, err := filepath.Rel(folder, path)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			found[filepath.ToSlash(name)] = "folder of a link"
			return nil
		}
		content, err := os.ReadFile(path)
		found[filepath.ToSlash(name)] = string(content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func writeFile(t testing.TB, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, megatest.FileTime, megatest.FileTime); err != nil {
		t.Fatal(err)
	}
}

// running is a download in the background.
type running struct {
	t        testing.TB
	stop     context.CancelFunc
	finished chan struct{}
	result   domain.DownloadExecutionResult
	err      error

	mutex sync.Mutex
	text  string
}

func (e *environment) start(request Request) *running {
	ctx, cancel := context.WithCancel(e.t.Context())
	r := &running{t: e.t, stop: cancel, finished: make(chan struct{})}
	go func() {
		defer close(r.finished)
		r.result, r.err = e.Download(ctx, request, Hooks{Output: r.write})
	}()
	return r
}

func (r *running) write(chunk string) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.text += chunk
}

func (r *running) output() string {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.text
}

// wait returns the status and the message of the result.
func (r *running) wait() []string {
	r.t.Helper()
	<-r.finished
	if r.err != nil {
		r.t.Fatal(r.err)
	}
	return []string{r.result.Status, text(r.result.Message)}
}

// awaitOutput waits until the live output contains a text.
func (r *running) awaitOutput(want string) {
	r.t.Helper()
	for begin := time.Now(); !strings.Contains(r.output(), want); time.Sleep(5 * time.Millisecond) {
		if time.Since(begin) > 15*time.Second {
			r.t.Fatalf("the output does not contain %q: %s", want, r.output())
		}
	}
}

func (r *running) wantOutput(want string) {
	r.t.Helper()
	if !strings.Contains(r.output(), want) {
		r.t.Errorf("the output does not contain %q: %s", want, r.output())
	}
}

// clock replaces the ticks of the watch, so that tests decide when time passes.
type clock chan time.Time

func (e *environment) setClock() clock {
	c := make(clock)
	e.timing.ticks = func() (<-chan time.Time, func()) { return c, func() {} }
	return c
}

// pass lets time pass for a download that runs mega-get, or returns false when the download stops.
func (c clock) pass(r *running, duration time.Duration) bool {
	for range duration / checkInterval {
		select {
		case c <- time.Time{}:
		case <-r.finished:
			return false
		case <-time.After(15 * time.Second):
			r.t.Fatal("nobody watches the download")
		}
	}
	return true
}

const (
	continuing    = "Continuing the earlier transfer of this link in MEGAcmd.\n"
	fileContent   = "0123456789"
	stateOfPaused = "video.mp4 PAUSED"
)

// serveVideo makes the first link of the environment a file that waits after four bytes.
func (e *environment) serveVideo(wait megatest.Wait) *megatest.TransferServer {
	return e.fake.Serve(map[string]megatest.File{url(1): {Name: "video.mp4", Content: fileContent, Wait: wait, After: 4}})
}

func (e *environment) output() string {
	return filepath.Join(e.settings.DownloadsDir, "Download Actor", e.record)
}

// resume finishes an interrupted download.
func (e *environment) resume(id int64) *running {
	e.t.Helper()
	request, err := e.ResumeRequest(e.t.Context(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.start(request)
}

func TestStoppedTransferContinuesWithItsPartialFile(t *testing.T) {
	t.Parallel()
	video := func(e *environment) Request {
		return Request{Record: e.record, Types: new("mp4"), OnlyUndownloaded: true}
	}
	for name, test := range map[string]struct {
		wait   megatest.Wait
		reason interruption
		stop   func(e *environment, c clock, r *running)
	}{
		"cancelled": {megatest.Stall, stopped, func(_ *environment, _ clock, r *running) { r.stop() }},
		"quota used up": {megatest.Quota, quotaUsed, func(_ *environment, c clock, r *running) {
			r.awaitOutput("Transfer quota exceeded")
			c.pass(r, 2*quotaLimit)
		}},
		"stalled": {megatest.Stall, stalled, func(e *environment, c clock, r *running) {
			if !c.pass(r, stallLimit) {
				e.t.Error("the download stopped too early")
			}
			c.pass(r, 2*checkInterval)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := setup(t)
			server, clock := e.serveVideo(test.wait), e.setClock()
			first := e.start(video(e))
			state := "video.mp4 ACTIVE"
			if test.wait == megatest.Quota {
				state = "video.mp4 RETRYING"
			}
			server.AwaitTransfers(state)
			test.stop(e, clock, first)
			equal(t, "result", first.wait(), []string{"interrupted", test.reason.Error()})
			equal(t, "row", e.row(first.result.DownloadID), row{"interrupted", "-", test.reason.Error(), []string{"interrupted - " + test.reason.Error()}})
			equal(t, "transfers", server.Transfers(), []string{stateOfPaused})
			if test.reason != stopped {
				first.wantOutput(test.reason.Error())
			}

			server.Unblock(url(1))
			second := e.resume(first.result.DownloadID)
			equal(t, "resumed", second.wait(), []string{"completed", "-"})
			second.wantOutput(continuing)
			second.wantOutput("Download finished: " + filepath.Join(e.output(), "video.mp4") + "\n")
			equal(t, "files", files(t, e.output()), map[string]string{"video.mp4": fileContent})
			equal(t, "bytes from MEGA", server.Received(url(1)), len(fileContent))
		})
	}
}

func TestShutdownStopsTheTransfer(t *testing.T) {
	t.Parallel()
	e := setup(t)
	server := e.serveVideo(megatest.Stall)
	manager, err := jobs.New(1)
	if err != nil {
		t.Fatal(err)
	}
	request := Request{Record: e.record, Types: new("mp4")}
	job, err := manager.StartDownload(request.Target(), request.Options(), func(ctx context.Context, output func(string)) (domain.DownloadExecutionResult, error) {
		return e.Download(ctx, request, Hooks{Output: output})
	})
	if err != nil {
		t.Fatal(err)
	}
	server.AwaitTransfers("video.mp4 ACTIVE")
	if err := manager.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	equal(t, "transfers", server.Transfers(), []string{stateOfPaused})
	job, err = manager.Get(job.ID)
	equal(t, "job", []any{job.Status, *job.Error, err}, []any{jobs.Failed, stopped.Error(), nil})

	server.Unblock(url(1))
	equal(t, "resumed", e.resume(1).wait(), []string{"completed", "-"})
	equal(t, "bytes from MEGA", server.Received(url(1)), len(fileContent))
}

func TestStopLeavesOtherTransfersAlone(t *testing.T) {
	t.Parallel()
	e := setup(t)
	// Both files have the same name and go to the same folder.
	server := e.fake.Serve(map[string]megatest.File{
		url(1): {Name: "same.zip", Content: "first", Wait: megatest.Stall, After: 1},
		url(2): {Name: "same.zip", Content: "second", Wait: megatest.Stall, After: 1},
	})
	first := e.start(Request{Record: e.record, LinkIDs: e.links[:1]})
	server.AwaitTransfers("same.zip ACTIVE")
	second := e.start(Request{Record: e.record, LinkIDs: e.links[1:2]})
	server.AwaitTransfers("same.zip ACTIVE", "same.zip ACTIVE")
	first.stop()
	equal(t, "first", first.wait(), []string{"interrupted", stopped.Error()})
	equal(t, "transfers", server.Transfers(), []string{"same.zip PAUSED", "same.zip ACTIVE"})

	server.Unblock(url(2))
	equal(t, "second", second.wait(), []string{"completed", "-"})
	server.Unblock(url(1))
	resumed := e.resume(first.result.DownloadID)
	equal(t, "resumed", resumed.wait(), []string{"completed", "-"})
	resumed.wantOutput("Another file has the name same.zip, so the new one is same (1).zip.\n")
	equal(t, "files", files(t, e.output()), map[string]string{"same.zip": "second", "same (1).zip": "first"})
}

func TestDownloadWithoutMegaTransfers(t *testing.T) {
	t.Parallel()
	e := setup(t)
	server := e.serveVideo(megatest.Stall)
	e.fake.Remove("mega-transfers")
	request := Request{Record: e.record, Types: new("mp4")}
	first := e.start(request)
	server.AwaitTransfers("video.mp4 ACTIVE")
	first.stop()
	equal(t, "result", first.wait(), []string{"interrupted", stopped.Error()})
	first.wantOutput("it may continue in MEGAcmd: MEGAcmd executable not found: ")
	equal(t, "transfers", server.Transfers(), []string{"video.mp4 ACTIVE"})

	// MEGAcmd refuses a second transfer to the same file.
	second := e.start(request)
	equal(t, "status", second.wait()[0], "failed")
	second.wantOutput("MEGAcmd still runs an earlier transfer of this link.")

	server.Unblock(url(1))
	equal(t, "result", e.start(request).wait(), []string{"completed", "-"})
	equal(t, "files", files(t, e.output()), map[string]string{"video.mp4": fileContent})
	equal(t, "bytes from MEGA", server.Received(url(1)), len(fileContent))
}

// TestTransferThatWasNeverStopped is a download after a crash of RecordTree.
func TestTransferThatWasNeverStopped(t *testing.T) {
	t.Parallel()
	e := setup(t)
	server := e.serveVideo(megatest.Stall)
	command, err := mega.FindExecutable(e.fake.Command("mega-transfers"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(command, command+".away"); err != nil {
		t.Fatal(err)
	}
	request := Request{Record: e.record, Types: new("mp4")}
	first := e.start(request)
	server.AwaitTransfers("video.mp4 ACTIVE")
	first.stop()
	first.wait()
	if err := os.Rename(command+".away", command); err != nil {
		t.Fatal(err)
	}

	second := e.start(request)
	second.awaitOutput(continuing)
	server.Unblock(url(1))
	equal(t, "result", second.wait(), []string{"completed", "-"})
	second.wantOutput("40.00% of 10 B\n")
	equal(t, "bytes from MEGA", server.Received(url(1)), len(fileContent))
}

func TestQuotaStopsEverythingThatNeedsIt(t *testing.T) {
	t.Parallel()
	e := setup(t)
	id, _ := e.addRecord("Batch Actor", "Older", domain.LinkItem{MegaURL: url("older"), FileType: new(".mp4")})
	e.addRecord("Batch Actor", "Newer", domain.LinkItem{MegaURL: url("newer"), FileType: new(".mp4")},
		domain.LinkItem{MegaURL: url("newer/2"), FileType: new(".mp4")})
	server, clock := e.fake.Serve(map[string]megatest.File{
		url("newer"): {Name: "newer.mp4", Content: fileContent, Wait: megatest.Quota, After: 4},
		url("older"): {Name: "older.mp4", Content: fileContent},
	}), e.setClock()

	batch := &running{t: t, finished: make(chan struct{})}
	var result domain.ActorDownloadResult
	go func() {
		defer close(batch.finished)
		result, batch.err = e.DownloadActor(t.Context(), ActorRequest{ActorID: e.actorID("Batch Actor"), Count: 5}, Hooks{Output: batch.write})
	}()
	batch.awaitOutput("Transfer quota exceeded")
	clock.pass(batch, 2*quotaLimit)
	<-batch.finished
	equal(t, "error", batch.err, nil)
	equal(t, "records", []int{int(result.SelectedCount), len(result.Results)}, []int{2, 1})
	equal(t, "message", text(result.Message), quotaUsed.Error())
	equal(t, "row", e.row(1).Items, []string{"interrupted - " + quotaUsed.Error(), "interrupted - " + quotaUsed.Error()})

	// A download that starts meanwhile ends at once and leaves nothing behind.
	next := e.start(Request{Record: fmt.Sprint(id)})
	equal(t, "next", next.wait(), []string{"interrupted", quotaUsed.Error()})
	equal(t, "files", files(t, next.result.OutputDir), map[string]string{})
	equal(t, "transfers", server.Transfers(), []string{"newer.mp4 PAUSED"})

	// Resuming too early runs into the same limit and keeps the partial file.
	early := e.resume(1)
	early.awaitOutput(continuing)
	clock.pass(early, 2*quotaLimit)
	equal(t, "early", early.wait(), []string{"interrupted", quotaUsed.Error()})
	server.Unblock(url("newer"))
	equal(t, "resumed", e.resume(1).wait(), []string{"completed", "-"})
	equal(t, "bytes from MEGA", server.Received(url("newer")), len(fileContent))
	equal(t, "next resumed", e.resume(next.result.DownloadID).wait(), []string{"completed", "-"})
}

func TestExistingFilesStay(t *testing.T) {
	t.Parallel()
	content := strings.Repeat("x", 100) // The size of the first link.
	for name, test := range map[string]struct {
		existing map[string]string
		want     map[string]string // Added files.
		received int
	}{
		"same file":           {map[string]string{"video.mp4": content}, nil, 0},
		"other content":       {map[string]string{"video.mp4": "mine"}, map[string]string{"video (1).mp4": content}, 100},
		"other, same size":    {map[string]string{"video.mp4": strings.Repeat("y", 100)}, map[string]string{"video (1).mp4": content}, 100},
		"numbers in use":      {map[string]string{"video.mp4": strings.Repeat("y", 100), "video (1).mp4": "1", "video (3).mp4": "3"}, map[string]string{"video (2).mp4": content}, 100},
		"same under a number": {map[string]string{"video.mp4": "mine", "video (1).mp4": content}, map[string]string{"video (2).mp4": content}, 100},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := setup(t)
			server := e.fake.Serve(map[string]megatest.File{url(1): {Name: "video.mp4", Content: content}})
			want := map[string]string{}
			for name, content := range test.existing {
				writeFile(t, filepath.Join(e.output(), name), content)
				want[name] = content
			}
			for name, content := range test.want {
				want[name] = content
			}
			equal(t, "result", e.start(Request{Record: e.record, Types: new("mp4")}).wait(), []string{"completed", "-"})
			equal(t, "files", files(t, e.output()), want)
			equal(t, "bytes from MEGA", server.Received(url(1)), test.received)
		})
	}
}

func TestPlaceMovesFoldersIntoFolders(t *testing.T) {
	t.Parallel()
	from, to := t.TempDir(), t.TempDir()
	for name, content := range map[string]string{
		"Folder/a.txt": "same", "Folder/b.txt": "new", "Folder/Sub/c.txt": "c", "Folder/.getxfer.1.2.mega": "part",
		"File/d.txt": "d", "e.txt": "e", ".getxfer.1.3.mega": "part",
	} {
		writeFile(t, filepath.Join(from, name), content)
	}
	for name, content := range map[string]string{"Folder/a.txt": "same", "Folder/b.txt": "old", "File": "a file"} {
		writeFile(t, filepath.Join(to, name), content)
	}
	f := &fetch{write: func(string) {}}
	if err := f.place(from, to); err != nil {
		t.Fatal(err)
	}
	equal(t, "moved", files(t, to), map[string]string{
		"Folder/a.txt": "same", "Folder/b.txt": "old", "Folder/b (1).txt": "new", "Folder/Sub/c.txt": "c",
		"File": "a file", "File (1)/d.txt": "d", "e.txt": "e",
	})
	equal(t, "left", files(t, from), map[string]string{"Folder/.getxfer.1.2.mega": "part", ".getxfer.1.3.mega": "part"})

	f.clean(from, false)
	equal(t, "partial files", len(files(t, from)), 2)
	f.clean(from, true)
	if _, err := os.Stat(from); !os.IsNotExist(err) {
		t.Errorf("the folder of the link is still there: %v", err)
	}
}

func TestMoveNeverReplacesAFile(t *testing.T) {
	t.Parallel()
	for name, move := range map[string]func(source, target string) error{"with links": move, "without links": moveWithoutLink} {
		folder := t.TempDir()
		source, taken := filepath.Join(folder, "new"), filepath.Join(folder, "taken")
		writeFile(t, source, "new")
		writeFile(t, taken, "old")
		if err := move(source, taken); !errors.Is(err, fs.ErrExist) {
			t.Errorf("%s: got %v", name, err)
		}
		equal(t, name, files(t, folder), map[string]string{"new": "new", "taken": "old"})
		equal(t, name, move(source, filepath.Join(folder, "free")), nil)
		equal(t, name, files(t, folder), map[string]string{"free": "new", "taken": "old"})
		if move(filepath.Join(folder, "missing"), filepath.Join(folder, "target")) == nil {
			t.Errorf("%s: moved a missing file", name)
		}
		equal(t, name, files(t, folder), map[string]string{"free": "new", "taken": "old"})
	}
}

func TestSameLinkDownloadsOnceAtATime(t *testing.T) {
	t.Parallel()
	e := setup(t)
	server := e.serveVideo(megatest.Stall)
	request := Request{Record: e.record, Types: new("mp4")}
	first := e.start(request)
	server.AwaitTransfers("video.mp4 ACTIVE")
	second, third := e.start(request), e.start(request)
	second.awaitOutput("Waiting for another download of the same link.")
	third.awaitOutput("Waiting for another download of the same link.")
	third.stop()
	equal(t, "third", third.wait(), []string{"interrupted", stopped.Error()})
	equal(t, "transfers", server.Transfers(), []string{"video.mp4 ACTIVE"})
	server.Unblock(url(1))
	equal(t, "first", first.wait(), []string{"completed", "-"})
	equal(t, "second", second.wait(), []string{"completed", "-"})
	equal(t, "files", files(t, e.output()), map[string]string{"video.mp4": fileContent})
}

func TestWatch(t *testing.T) {
	t.Parallel()
	const quota = "Transfer quota exceeded. More text.\n"
	minutes := func(n int) int { return n * int(time.Minute/checkInterval) }
	for name, test := range map[string]struct {
		event  func(w *watch, look int) string // What happens before a look; returns the files.
		reason interruption
		looks  int
	}{
		"nothing arrives":        {func(*watch, int) string { return "" }, stalled, minutes(15)},
		"files grow for a while": {func(_ *watch, look int) string { return fmt.Sprint(min(look, 100)) }, stalled, 100 + minutes(15)},
		"progress for a while": {func(w *watch, look int) string {
			w.hear(fmt.Sprintf("TRANSFERRING ||#...||(%d/900 MB:   1.00 %%) \n", min(look, 100)))
			return ""
		}, stalled, 100 + minutes(15)},
		"same progress again": {func(w *watch, _ int) string { w.hear("||(1/900 MB:   1.00 %) \n"); return "" }, stalled, 1 + minutes(15)},
		"quota": {func(w *watch, look int) string {
			if look == 10 {
				w.hear(quota)
			}
			return fmt.Sprint(min(look, 12)) // What was on its way still arrives.
		}, quotaUsed, 12 + minutes(1)},
		"quota after a stall": {func(w *watch, look int) string {
			if look == 30 {
				w.hear(quota)
			}
			return ""
		}, quotaUsed, 30},
		"quota of another transfer": {func(w *watch, look int) string {
			if look == 10 {
				w.hear(quota)
			}
			return fmt.Sprint(min(look, 50))
		}, stalled, 50 + minutes(15)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := &watch{}
			for look := 1; look <= 1000; look++ {
				if err := w.look(test.event(w, look)); err != nil {
					equal(t, "reason", err, error(test.reason))
					equal(t, "number of looks", look, test.looks)
					return
				}
			}
			t.Error("the watch never stopped")
		})
	}
	equal(t, "message names the limit", strings.Contains(string(stalled), fmt.Sprintf("%.0f minutes", stallLimit.Minutes())), true)
}
