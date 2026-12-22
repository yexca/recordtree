package transfer

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/mega/megatest"
	"github.com/yexca/recordtree/internal/store"
)

func TestMain(m *testing.M) { megatest.Main(m) }

// fakeDisk has that many free bytes.
type fakeDisk int64

func (d *fakeDisk) FreeBytes(string) (int64, error) { return int64(*d), nil }

// environment is a library with a fake MEGAcmd. Its first record has the links url(1) to url(3)
// with the types .mp4, .m4a, and .par2, and the sizes 100, 200, and 300.
type environment struct {
	*Service
	t        testing.TB
	dir      string
	settings config.Config
	db       *store.DB
	disk     *fakeDisk
	fake     *megatest.Fake
	record   string
	recordID int64
	links    []int64
}

func url(name any) string { return fmt.Sprint("https://example.invalid/file/", name) }

func setup(t testing.TB) *environment {
	t.Helper()
	dir, err := config.AbsolutePath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &environment{t: t, dir: dir, disk: new(fakeDisk(1 << 40)), fake: megatest.Install(t), settings: config.Default()}
	e.settings.DatabasePath = filepath.Join(dir, "library.sqlite3")
	e.settings.DownloadsDir = filepath.Join(dir, "files")
	e.settings.LogsDir = filepath.Join(dir, "logs")
	e.settings.CacheDir = filepath.Join(dir, "temporary")
	e.settings.MegaGet = e.fake.Command("mega-get")
	e.settings.MegaWhoami = e.fake.Command("mega-whoami")
	e.settings.MegaLogin = e.fake.Command("mega-login")
	e.settings.MegaLogout = e.fake.Command("mega-logout")
	e.saveSettings()
	if e.db, err = store.Open(t.Context(), e.settings.DatabasePath); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.db.Close() })
	if err := e.db.InitializeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.Service = New(e.db, filepath.Join(dir, "config.toml"), e.disk)
	e.timing.poll, e.timing.settle = 10*time.Millisecond, 50*time.Millisecond
	e.recordID, e.links = e.addRecord("Download Actor", "Download title",
		domain.LinkItem{MegaURL: url(1), FileType: new(".mp4"), SizeBytes: 100},
		domain.LinkItem{MegaURL: url(2), FileType: new(".m4a"), SizeBytes: 200},
		domain.LinkItem{MegaURL: url(3), FileType: new(".par2"), SizeBytes: 300},
	)
	e.record = fmt.Sprint(e.recordID)
	return e
}

func (e *environment) saveSettings() {
	e.t.Helper()
	if _, err := config.Save(filepath.Join(e.dir, "config.toml"), e.settings); err != nil {
		e.t.Fatal(err)
	}
}

func (e *environment) write(change func(ctx context.Context, tx *store.Tx) error) {
	e.t.Helper()
	ctx := e.t.Context()
	if err := e.db.Write(ctx, func(tx *store.Tx) error { return change(ctx, tx) }); err != nil {
		e.t.Fatal(err)
	}
}

func (e *environment) addRecord(actor, title string, links ...domain.LinkItem) (id int64, linkIDs []int64) {
	e.t.Helper()
	const now = "2026-01-02T03:04:05.678Z"
	e.write(func(ctx context.Context, tx *store.Tx) (err error) {
		record := &domain.ImportRecord{ActorRaw: actor, Title: title, SourceName: "Source", DeliveryDate: new("2026-01-02")}
		if id, err = tx.InsertGroup(ctx, record, domain.BuildSourceKey(record), now); err != nil {
			return err
		}
		for i := range links {
			links[i].LinkOrder = int64(i + 1)
			linkID, err := tx.InsertLink(ctx, id, &links[i], now)
			if err != nil {
				return err
			}
			linkIDs = append(linkIDs, linkID)
		}
		return tx.ReplaceActorMapping(ctx, id, actor)
	})
	return id, linkIDs
}

func (e *environment) actorID(name string) int64 {
	e.t.Helper()
	actors, err := e.db.SearchActors(e.t.Context(), name, 1)
	if err != nil || len(actors) != 1 {
		e.t.Fatal(actors, err)
	}
	return actors[0].ID
}

// addDownload records an attempt of one link with the same status for both.
func (e *environment) addDownload(recordID, linkID int64, status string) (id int64) {
	e.t.Helper()
	e.write(func(ctx context.Context, tx *store.Tx) (err error) {
		if id, err = tx.CreateDownload(ctx, store.NewDownload{RecordGroupID: recordID, Status: status}); err != nil {
			return err
		}
		item, err := tx.CreateDownloadItem(ctx, id, linkID)
		if err != nil {
			return err
		}
		return tx.FinishDownloadItem(ctx, item, status, nil, nil)
	})
	return id
}

func (e *environment) script(replies map[string]megatest.Reply) {
	e.fake.SetScript(megatest.Script{Whoami: megatest.Reply{Stdout: "Account: test\n"}, Get: replies})
}

func (e *environment) download(request Request, hooks Hooks) domain.DownloadExecutionResult {
	e.t.Helper()
	result, err := e.Download(e.t.Context(), request, hooks)
	if err != nil {
		e.t.Fatal(err)
	}
	return result
}

// row is what a test compares of a recorded download.
type row struct {
	Status   string
	ExitCode string
	Message  string
	Items    []string // Status, exit code, and message of each item.
}

func (e *environment) row(downloadID int64) row {
	e.t.Helper()
	download, err := e.db.GetDownload(e.t.Context(), downloadID)
	if err != nil {
		e.t.Fatal(err)
	}
	items, err := e.db.ListDownloadItems(e.t.Context(), downloadID)
	if err != nil {
		e.t.Fatal(err)
	}
	result := row{download.Status, text(download.MegaExitCode), text(download.Message), nil}
	for _, item := range items {
		result.Items = append(result.Items, fmt.Sprintf("%s %s %s", item.Status, text(item.MegaExitCode), text(item.Message)))
	}
	return result
}

func text[T any](value *T) string {
	if value == nil {
		return "-"
	}
	return fmt.Sprint(*value)
}

func equal(t testing.TB, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\ngot  %+v\nwant %+v", what, got, want)
	}
}

func wantError[E error](t testing.TB, err error, text string) {
	t.Helper()
	if _, ok := errors.AsType[E](err); !ok || !strings.Contains(err.Error(), text) {
		t.Errorf("got error %T %v, want %T containing %q", err, err, *new(E), text)
	}
}

func fileTypes(plan *domain.DownloadPlan) []string {
	var types []string
	for _, link := range plan.SelectedLinks {
		types = append(types, *link.FileType)
	}
	return types
}

func TestPlanFiltersLinksAndAddsTheMargin(t *testing.T) {
	t.Parallel()
	e := setup(t)
	plan := func(request Request) *domain.DownloadPlan {
		t.Helper()
		request.Record = e.record
		plan, err := e.Plan(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}

	byDefault := plan(Request{})
	equal(t, "types", fileTypes(byDefault), []string{".mp4", ".m4a"})
	equal(t, "selected bytes", byDefault.SelectedBytes, int64(300))
	equal(t, "margin", byDefault.MarginBytes, int64(10240*1024*1024))
	equal(t, "required bytes", byDefault.RequiredBytes, int64(10240*1024*1024+300))
	equal(t, "free bytes", *byDefault.FreeBytesBefore, int64(1<<40))
	equal(t, "output", byDefault.OutputDir, filepath.Join(e.settings.DownloadsDir, "Download Actor", e.record))
	equal(t, "type filter", byDefault.TypeFilter, domain.TypeFilter(nil))

	equal(t, "with .par2", fileTypes(plan(Request{IncludePar2: true})), []string{".mp4", ".m4a", ".par2"})
	equal(t, "one type", fileTypes(plan(Request{Types: new(" MP4 ,")})), []string{".mp4"})
	equal(t, "blank types", fileTypes(plan(Request{Types: new(" , ")})), []string{".mp4", ".m4a"})
	equal(t, "output", plan(Request{Output: filepath.Join(e.dir, "a", "..", "b")}).OutputDir, filepath.Join(e.dir, "b"))

	_, err := e.Plan(t.Context(), Request{Record: e.record, Types: new("par2")})
	wantError[*domain.ValidationError](t, err, "No links selected after excluding .par2 and applying --types .par2.")
	_, err = e.Plan(t.Context(), Request{Record: "999"})
	wantError[*domain.NotFoundError](t, err, "Record not found: 999")

	e.settings.IncludePar2ByDefault = true
	e.settings.FolderTemplate = "{source}/{title_safe}"
	e.saveSettings()
	changed := plan(Request{})
	equal(t, "types with .par2 by default", fileTypes(changed), []string{".mp4", ".m4a", ".par2"})
	equal(t, "output of another template", changed.OutputDir, filepath.Join(e.settings.DownloadsDir, "Source", "Download title"))
	_, err = e.Plan(t.Context(), Request{Record: e.record, Types: new("txt,pdf")})
	wantError[*domain.ValidationError](t, err, "No links selected after including .par2 and applying --types .pdf,.txt.")
}

func TestPlanSelectsChosenLinks(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.addDownload(e.recordID, e.links[0], "completed")

	// Chosen links skip the .par2 and type filters and keep the order of the record.
	plan, err := e.Plan(t.Context(), Request{Record: e.record, Types: new("m4a"), LinkIDs: []int64{e.links[2], e.links[0]}})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "types", fileTypes(plan), []string{".mp4", ".par2"})
	equal(t, "selected bytes", plan.SelectedBytes, int64(400))
	equal(t, "include .par2", plan.IncludePar2, true)
	equal(t, "type filter", plan.TypeFilter, domain.TypeFilter(nil))

	for message, request := range map[string]Request{
		"No links selected: every selected link is already downloaded.": {OnlyUndownloaded: true, LinkIDs: e.links[:1]},
		"No links selected.": {LinkIDs: []int64{}},
		fmt.Sprintf("Not active links of record %d: 998, 999", e.recordID): {LinkIDs: []int64{999, e.links[0], 998}},
	} {
		request.Record = e.record
		_, err := e.Plan(t.Context(), request)
		wantError[*domain.ValidationError](t, err, message)
	}
}

func TestPlanNeedsAnExistingFolder(t *testing.T) {
	t.Parallel()
	e := setup(t)
	file := filepath.Join(e.dir, "file")
	if err := os.WriteFile(file, nil, 0o666); err != nil {
		t.Fatal(err)
	}
	folder, err := nearestFolder(filepath.Join(file, "a", "b"))
	equal(t, "folder above a file", folder, e.dir)
	equal(t, "error", err, nil)
	free, err := SystemDisk{}.FreeBytes(folder)
	if err != nil || free <= 0 {
		t.Errorf("free space is %d, %v", free, err)
	}
	if runtime.GOOS == "windows" {
		_, err = nearestFolder(`\\?\Volume{00000000-0000-0000-0000-000000000000}\a`)
		wantError[*domain.ValidationError](t, err, "No existing parent directory for output path: ")
	}
	_, err = SystemDisk{}.FreeBytes(filepath.Join(e.dir, "missing"))
	if err == nil {
		t.Error("free space of a missing folder")
	}
}

func TestDownloadRecordsMixedResults(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.script(map[string]megatest.Reply{
		url(1): {Stdout: "downloading\r100%\n"},
		url(2): {Stdout: "bad\n", Stderr: "failed\n", Exit: 7},
	})
	var chunks []string
	result := e.download(Request{Record: e.record, Types: new("mp4,m4a")}, Hooks{Output: func(chunk string) { chunks = append(chunks, chunk) }})

	output := filepath.Join(e.settings.DownloadsDir, "Download Actor", e.record)
	equal(t, "result", result, domain.DownloadExecutionResult{
		DownloadID: result.DownloadID, RecordGroupID: e.recordID, Status: "failed", Completed: 1, Failed: 1, OutputDir: output,
	})
	equal(t, "row", e.row(result.DownloadID), row{"failed", "7", "completed=1 failed=1", []string{
		"completed 0 downloading\n100%\n", "failed 7 bad\n\nfailed\n",
	}})
	equal(t, "calls", e.fake.Calls(), [][]string{
		{"whoami"}, {"get", "--", url(1), linkFolder(output, url(1))}, {"get", "--", url(2), linkFolder(output, url(2))},
	})
	equal(t, "files", files(t, output), map[string]string{})
	if info, err := os.Stat(output); err != nil || !info.IsDir() {
		t.Errorf("output folder: %v", err)
	}

	slices.Sort(chunks[2:]) // The order of the two outputs of a command is not known.
	equal(t, "chunks", chunks, []string{"downloading\n", "100%\n", "bad\n", "failed\n"})
	log, err := e.Log(t.Context(), result.DownloadID)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "length of the log", len(log), len(strings.Join(chunks, "")))
	if !strings.HasPrefix(log, "downloading\n100%\n") {
		t.Errorf("log is %q", log)
	}

	// A silent link has no message, and a silent download has no log.
	e.script(nil)
	silent := e.download(Request{Record: e.record, Types: new("mp4")}, Hooks{})
	equal(t, "row", e.row(silent.DownloadID), row{"completed", "0", "completed=1 failed=0", []string{"completed 0 -"}})
	_, err = e.Log(t.Context(), silent.DownloadID)
	wantError[*domain.NotFoundError](t, err, fmt.Sprintf("Download log file is missing: %d", silent.DownloadID))
}

func TestPreflightBlocksADownload(t *testing.T) {
	t.Parallel()
	const notLoggedInText = "MEGA is not logged in. Use Settings or run mega-login."
	missing := filepath.Join(t.TempDir(), "missing")
	for name, test := range map[string]struct {
		change  func(e *environment)
		message string
		calls   [][]string
	}{
		"missing mega-whoami": {
			func(e *environment) { e.settings.MegaWhoami, e.settings.MegaGet = missing+"-whoami", missing+"-get" },
			"MEGAcmd executable not found: " + missing + "-whoami", nil,
		},
		"missing mega-get": {
			func(e *environment) { e.settings.MegaGet = missing; *e.disk = 0 },
			"MEGAcmd executable not found: " + missing, nil,
		},
		"not logged in": {
			func(e *environment) {
				e.fake.SetScript(megatest.Script{Whoami: megatest.Reply{Stderr: "Not logged in.\n", Exit: 57}})
				*e.disk = 0
			},
			notLoggedInText, [][]string{{"whoami"}},
		},
		"low disk space": {
			func(e *environment) { *e.disk = 1024 },
			"Insufficient disk space: required=10737418340 free=1024", [][]string{{"whoami"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := setup(t)
			test.change(e)
			e.saveSettings()
			result := e.download(Request{Record: e.record, Types: new("mp4")}, Hooks{
				Confirm: func(*domain.DownloadPlan) bool { t.Error("asked to confirm a blocked download"); return true },
			})
			equal(t, "status", result.Status, "blocked")
			equal(t, "message", *result.Message, test.message)
			equal(t, "row", e.row(result.DownloadID), row{"blocked", "-", test.message, nil})
			equal(t, "calls", e.fake.Calls(), test.calls)
			if _, err := os.Stat(e.settings.DownloadsDir); err == nil {
				t.Error("a blocked download created its folder")
			}
			// A blocked download can be resumed when the problem is solved.
			request, err := e.ResumeRequest(t.Context(), result.DownloadID)
			equal(t, "error", err, nil)
			equal(t, "record", request.Record, e.record)
		})
	}
}

func TestDeclinedDownloadIsRecordedAsCancelled(t *testing.T) {
	t.Parallel()
	e := setup(t)
	var asked *domain.DownloadPlan
	result := e.download(Request{Record: e.record}, Hooks{Confirm: func(plan *domain.DownloadPlan) bool { asked = plan; return false }})
	equal(t, "status", result.Status, "cancelled")
	equal(t, "planned links", fileTypes(asked), []string{".mp4", ".m4a"})
	equal(t, "row", e.row(result.DownloadID), row{"cancelled", "-", "Cancelled by user.", nil})
	equal(t, "links", e.fake.Links(), []string(nil))
	if _, err := os.Stat(e.settings.DownloadsDir); err == nil {
		t.Error("a declined download created its folder")
	}
	request, err := e.ResumeRequest(t.Context(), result.DownloadID)
	equal(t, "error", err, nil)
	equal(t, "status of the resumed download", e.download(request, Hooks{}).Status, "completed")
}

func TestConfiguredMarginDecidesWhetherADownloadStarts(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.settings.SafetyMarginPercent, e.settings.SafetyMarginMinMB = 50, 0
	e.saveSettings()
	for free, status := range map[int64]string{899: "blocked", 900: "completed"} {
		*e.disk = fakeDisk(free)
		equal(t, fmt.Sprint("status with ", free, " free bytes"), e.download(Request{Record: e.record, IncludePar2: true}, Hooks{}).Status, status)
	}
}

func TestLinkWithoutATypeIsDownloaded(t *testing.T) {
	t.Parallel()
	e := setup(t)
	id, _ := e.addRecord("Another Actor", "Unknown type", domain.LinkItem{MegaURL: url("first")}, domain.LinkItem{MegaURL: url("second"), FileType: new(".zip")})
	record, err := e.db.GetRecord(t.Context(), fmt.Sprint(id))
	if err != nil {
		t.Fatal(err)
	}
	// The source key names a record like its id does. The exit code of a download is that of its last link.
	e.script(map[string]megatest.Reply{url("first"): {Exit: 9}})
	result := e.download(Request{Record: record.SourceKey}, Hooks{})
	equal(t, "links", e.fake.Links(), []string{url("first"), url("second")})
	equal(t, "row", e.row(result.DownloadID), row{"failed", "0", "completed=1 failed=1", []string{"failed 9 -", "completed 0 -"}})

	e.script(nil)
	request, err := e.ResumeRequest(t.Context(), result.DownloadID)
	equal(t, "error", err, nil)
	equal(t, "resumed record", request.Record, record.SourceKey)
	e.download(request, Hooks{})
	equal(t, "links", e.fake.Links(), []string{url("first"), url("second")})
}

func TestLogKeepsTheWholeOutput(t *testing.T) {
	t.Parallel()
	e := setup(t)
	var output strings.Builder
	for i := range 100_000 {
		fmt.Fprintf(&output, "line %06d\n", i)
	}
	e.script(map[string]megatest.Reply{url(1): {Stdout: output.String()}})
	result := e.download(Request{Record: e.record, Types: new("mp4")}, Hooks{})
	log, err := e.Log(t.Context(), result.DownloadID)
	if err != nil || log != output.String() {
		t.Errorf("the log has %d of %d characters, %v", len(log), output.Len(), err)
	}
	if message := e.row(result.DownloadID).Items[0]; len(message) > 5000 {
		t.Errorf("the message of the item has %d characters", len(message))
	}
}

// The folder settings can change between a download and its resumption.
func TestResumedDownloadKeepsItsFolder(t *testing.T) {
	t.Parallel()
	e := setup(t)
	for name, output := range map[string]string{"chosen": filepath.Join(e.dir, "chosen"), "configured": ""} {
		e.settings.FolderTemplate = "{title_safe}"
		e.saveSettings()
		e.script(map[string]megatest.Reply{url(1): {Exit: 9}})
		first := e.download(Request{Record: e.record, Types: new("mp4"), Output: output}, Hooks{})
		e.settings.FolderTemplate = "{source}"
		e.saveSettings()
		e.script(nil)
		request, err := e.ResumeRequest(t.Context(), first.DownloadID)
		if err != nil {
			t.Fatal(err)
		}
		second := e.download(request, Hooks{})
		equal(t, name, []string{second.Status, second.OutputDir}, []string{"completed", first.OutputDir})
	}
}

func TestRefusedLinkFailsAloneAndSaysWhy(t *testing.T) {
	t.Parallel()
	e := setup(t)
	id, _ := e.addRecord("Refused Actor", "Refused title",
		domain.LinkItem{MegaURL: url(`4" other-folder --password=`), FileType: new(".mp4")},
		domain.LinkItem{MegaURL: "--password=" + url(5), FileType: new(".mp4")},
		domain.LinkItem{MegaURL: url("6&%PATH%^|"), FileType: new(".mp4")},
	)
	var live strings.Builder
	result := e.download(Request{Record: fmt.Sprint(id)}, Hooks{Output: func(chunk string) { live.WriteString(chunk) }})
	equal(t, "completed", []any{result.Status, result.Completed, result.Failed}, []any{"failed", int64(1), int64(2)})
	equal(t, "links", e.fake.Links(), []string{url("6&%PATH%^|")})
	items := e.row(result.DownloadID).Items
	for i, reason := range []string{"double quote", "cloud drive"} {
		if !strings.HasPrefix(items[i], "failed 1 The MEGA link") || !strings.Contains(items[i], reason) || strings.Contains(items[i], "example.invalid") {
			t.Errorf("item %d: %s", i, items[i])
		}
		if !strings.Contains(live.String(), reason) {
			t.Errorf("the live output does not contain %q", reason)
		}
	}
	log, err := e.Log(t.Context(), result.DownloadID)
	equal(t, "log", log, live.String())
	equal(t, "error", err, nil)
}

func TestRunningDownloadIsRecordedAndDoesNotBlockWriters(t *testing.T) {
	t.Parallel()
	e := setup(t)
	gate := megatest.NewGate(t)
	e.script(map[string]megatest.Reply{
		url(1): {Stdout: "first\n", Gate: gate.Address(), Hold: true}, url(2): {Gate: gate.Address(), Hold: true},
	})
	finished := make(chan error)
	go func() {
		_, err := e.Download(t.Context(), Request{Record: e.record}, Hooks{})
		finished <- err
	}()
	for _, want := range []row{
		{"running", "-", "-", []string{"running - -", "planned - -"}},
		{"running", "-", "-", []string{"completed 0 first\n", "running - -"}},
	} {
		command := gate.Arrive()
		equal(t, "row while MEGAcmd runs", e.row(1), want)
		e.addRecord("Another Actor", want.Items[0]) // Hangs when a transaction is open.
		command.Release()
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	equal(t, "row", e.row(1), row{"completed", "0", "completed=2 failed=0", []string{"completed 0 first\n", "completed 0 -"}})
}

func TestCancelledDownloadIsInterruptedAndResumes(t *testing.T) {
	t.Parallel()
	e := setup(t)
	gate := megatest.NewGate(t)
	e.script(map[string]megatest.Reply{url(2): {Stdout: "halfway\n", Gate: gate.Address(), Hold: true}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type outcome struct {
		result domain.DownloadExecutionResult
		err    error
	}
	finished := make(chan outcome)
	go func() {
		result, err := e.Download(ctx, Request{Record: e.record, IncludePar2: true, OnlyUndownloaded: true}, Hooks{})
		finished <- outcome{result, err}
	}()
	gate.Arrive()
	cancel()
	end := <-finished
	equal(t, "error", end.err, nil)
	equal(t, "result", []any{end.result.Status, end.result.Completed, *end.result.Message}, []any{"interrupted", int64(1), stopped.Error()})
	id := end.result.DownloadID
	equal(t, "row", e.row(id), row{"interrupted", "-", stopped.Error(), []string{
		"completed 0 -", "interrupted - " + stopped.Error(), "interrupted - " + stopped.Error(),
	}})
	items, err := e.db.ListDownloadItems(t.Context(), id)
	if err != nil || items[1].StartedAt == nil || items[1].FinishedAt == nil || items[2].StartedAt != nil {
		t.Errorf("times of the items: %+v, %v", items, err)
	}
	record, err := e.db.GetRecord(t.Context(), e.record)
	equal(t, "label", record.Downloaded, domain.DownloadedPartial)
	equal(t, "links", e.fake.Links(), []string{url(1), url(2)})

	// Nothing is left for the recovery at the next start.
	changed, err := e.MarkInterrupted(t.Context())
	equal(t, "recovered", []any{changed, err}, []any{int64(0), nil})

	e.script(nil)
	request, err := e.ResumeRequest(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	resumed := e.download(request, Hooks{})
	equal(t, "resumed", []any{resumed.Status, resumed.Completed, resumed.OutputDir}, []any{"completed", int64(2), end.result.OutputDir})
	equal(t, "links", e.fake.Links(), []string{url(2), url(3)})
}

func TestCancellationBeforeTheTransferRecordsNothing(t *testing.T) {
	t.Parallel()
	e := setup(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	gate := megatest.NewGate(t)
	e.fake.SetScript(megatest.Script{Whoami: megatest.Reply{Gate: gate.Address(), Hold: true}})
	go func() { gate.Arrive(); cancel() }()
	if _, err := e.Download(ctx, Request{Record: e.record}, Hooks{}); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	count, err := e.db.CountDownloads(t.Context(), store.DownloadFilter{})
	equal(t, "downloads", []any{count, err}, []any{int64(0), nil})
}

func TestStartupRecoveryKeepsCompletedItems(t *testing.T) {
	t.Parallel()
	e := setup(t)
	completed := e.addDownload(e.recordID, e.links[0], "completed")
	running := e.addDownload(e.recordID, e.links[1], "running")
	changed, err := e.MarkInterrupted(t.Context())
	equal(t, "changed", []any{changed, err}, []any{int64(1), nil})
	equal(t, "completed", e.row(completed).Status, "completed")
	const message = "Interrupted by application startup recovery; resume to continue the same MEGAcmd download."
	equal(t, "running", e.row(running), row{"interrupted", "-", message, []string{"interrupted - " + message}})
}

func TestActorBatch(t *testing.T) {
	t.Parallel()
	e := setup(t)
	var ids []string
	for i := range 5 {
		id, _ := e.addRecord("Batch Actor", fmt.Sprint("Batch title ", i), domain.LinkItem{MegaURL: url(fmt.Sprint("batch/", i)), FileType: new(".mp4")})
		ids = append(ids, fmt.Sprint(id))
	}
	actorID := e.actorID("Batch Actor")
	batch := func(ctx context.Context, request ActorRequest) domain.ActorDownloadResult {
		t.Helper()
		request.ActorID = actorID
		result, err := e.DownloadActor(ctx, request, Hooks{})
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "actor", result.ActorID, request.ActorID)
		return result
	}
	statuses := func(result domain.ActorDownloadResult) (statuses []string) {
		for _, download := range result.Results {
			statuses = append(statuses, download.Status)
		}
		return statuses
	}

	output := filepath.Join(e.dir, "chosen")
	first := batch(t.Context(), ActorRequest{Count: DefaultActorCount, Output: output})
	equal(t, "selected", first.SelectedCount, int64(3))
	equal(t, "statuses", statuses(first), []string{"completed", "completed", "completed"})
	equal(t, "links", e.fake.Links(), []string{url("batch/4"), url("batch/3"), url("batch/2")})
	equal(t, "output", first.Results[0].OutputDir, filepath.Join(output, ids[4]))

	gate := megatest.NewGate(t)
	e.script(map[string]megatest.Reply{url("batch/1"): {Gate: gate.Address(), Hold: true}})
	ctx, cancel := context.WithCancel(t.Context())
	go func() { gate.Arrive(); cancel() }()
	interrupted := batch(ctx, ActorRequest{Count: 5})
	equal(t, "statuses", statuses(interrupted), []string{"interrupted"})
	equal(t, "selected", interrupted.SelectedCount, int64(2))

	e.script(nil)
	equal(t, "rest", statuses(batch(t.Context(), ActorRequest{Count: 5})), []string{"completed", "completed"})
	nothing := batch(t.Context(), ActorRequest{Count: 5})
	equal(t, "selected", nothing.SelectedCount, int64(0))
	equal(t, "results", len(nothing.Results), 0)
	equal(t, "message", *nothing.Message, fmt.Sprintf("No undownloaded records found for actor id %d.", actorID))

	_, err := e.DownloadActor(t.Context(), ActorRequest{ActorID: 999, Count: 3}, Hooks{})
	wantError[*domain.NotFoundError](t, err, "999")
}

func TestActorBatchSkipsCompletedLinks(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.addDownload(e.recordID, e.links[0], "completed")
	result, err := e.DownloadActor(t.Context(), ActorRequest{ActorID: 1, Count: 3}, Hooks{})
	equal(t, "selected", []any{result.SelectedCount, err}, []any{int64(1), nil})
	equal(t, "links", e.fake.Links(), []string{url(2)})
}

func TestActorBatchSkipsRecordsWithNothingToDownload(t *testing.T) {
	t.Parallel()
	e := setup(t)
	link := func(name, fileType string) domain.LinkItem {
		return domain.LinkItem{MegaURL: url(name), FileType: &fileType}
	}
	e.addRecord("Skip Actor", "Oldest", link("oldest", ".mp4"))
	raced, racedLinks := e.addRecord("Skip Actor", "Raced", link("raced", ".mp4"))
	e.addRecord("Skip Actor", "Audio", link("audio", ".m4a"))
	partial, partialLinks := e.addRecord("Skip Actor", "Only par2 left", link("done", ".mp4"), link("left", ".par2"))
	e.addDownload(partial, partialLinks[0], "completed")
	e.addRecord("Skip Actor", "Only par2", link("par2", ".par2"))
	actorID := e.actorID("Skip Actor")
	batch := func(request ActorRequest, hooks Hooks) domain.ActorDownloadResult {
		t.Helper()
		request.ActorID = actorID
		result, err := e.DownloadActor(t.Context(), request, hooks)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}

	// Skipped records are newer than the others and do not use up the count.
	first := batch(ActorRequest{Count: 1}, Hooks{})
	equal(t, "selected", []any{first.SelectedCount, len(first.Results), first.Message}, []any{int64(1), 1, (*string)(nil)})
	equal(t, "links", e.fake.Links(), []string{url("audio")})

	none := batch(ActorRequest{Count: 5, Types: new("zip")}, Hooks{})
	equal(t, "nothing selected", []any{none.SelectedCount, len(none.Results)}, []any{int64(0), 0})
	equal(t, "message", *none.Message, fmt.Sprintf(
		"Nothing to download for actor id %d: the file type settings exclude every undownloaded link.", actorID))

	// A record that another download finishes while the batch runs does not end the batch.
	all := batch(ActorRequest{Count: 5, IncludePar2: true}, Hooks{Confirm: func(plan *domain.DownloadPlan) bool {
		if plan.RecordGroupID == partial {
			e.addDownload(raced, racedLinks[0], "completed")
		}
		return true
	}})
	equal(t, "selected", []any{all.SelectedCount, len(all.Results)}, []any{int64(4), 3})
	equal(t, "links", e.fake.Links(), []string{url("par2"), url("left"), url("oldest")})
}

// Libraries hold requests in this form.
func TestRequestJSON(t *testing.T) {
	t.Parallel()
	for want, request := range map[string]Request{
		`{"include_par2": false, "kind": "record", "link_ids": null, "only_undownloaded": false, "output": "/图书/a\"b", "record_id_or_key": "1", "types": null}`: {Record: "1"},
		`{"include_par2": true, "kind": "record", "link_ids": [2, 10], "only_undownloaded": true, "output": "/图书/a\"b", "record_id_or_key": "k<&>\n", "types": "mp4,m4a"}`: {
			Record: "k<&>\n", IncludePar2: true, OnlyUndownloaded: true, Types: new("mp4,m4a"), LinkIDs: []int64{10, 2, 10},
		},
		`{"include_par2": false, "kind": "record", "link_ids": [], "only_undownloaded": false, "output": "/图书/a\"b", "record_id_or_key": "1", "types": ""}`: {
			Record: "1", Types: new(""), LinkIDs: []int64{},
		},
	} {
		got, err := formatRequest(request, `/图书/a"b`)
		if err != nil || got != want {
			t.Errorf("got  %s, %v\nwant %s", got, err, want)
		}
	}
}

func TestResumeRequest(t *testing.T) {
	t.Parallel()
	e := setup(t)
	resume := func(requestJSON *string) (Request, error) {
		var id int64
		e.write(func(ctx context.Context, tx *store.Tx) (err error) {
			id, err = tx.CreateDownload(ctx, store.NewDownload{RecordGroupID: e.recordID, Status: "failed", RequestJSON: requestJSON})
			return err
		})
		return e.ResumeRequest(t.Context(), id)
	}
	for text, want := range map[string]Request{
		`{"kind": "record", "record_id_or_key": "1"}`: {Record: "1", OnlyUndownloaded: true},
		`{"include_par2": true, "kind": "record", "link_ids": null, "only_undownloaded": false, "output": "/out", "record_id_or_key": "key", "types": "mp4"}`: {
			Record: "key", IncludePar2: true, Types: new("mp4"), Output: "/out",
		},
		`{"kind": "record", "link_ids": [3, 4], "only_undownloaded": false, "record_id_or_key": "1", "types": 5, "output": " "}`: {
			Record: "1", OnlyUndownloaded: true, LinkIDs: []int64{3, 4},
		},
		`{"kind": "record", "link_ids": [], "record_id_or_key": "1"}`: {Record: "1", OnlyUndownloaded: true, LinkIDs: []int64{}},
	} {
		got, err := resume(&text)
		equal(t, text, got, want)
		equal(t, "error", err, nil)
	}
	_, err := resume(nil)
	wantError[*domain.ValidationError](t, err, "does not have resumable request metadata.")
	for text, message := range map[string]string{
		``:                 "does not have resumable request metadata.",
		`{"kind": `:        "has invalid request metadata.",
		`[1]`:              "cannot be resumed from this request type.",
		`{"kind":"actor"}`: "cannot be resumed from this request type.",
		`{"kind":"record","record_id_or_key":" "}`:                       "has invalid resume target.",
		`{"kind":"record","record_id_or_key":1}`:                         "has invalid resume target.",
		`{"kind":"record","record_id_or_key":"1","link_ids":[1,true]}`:   "has invalid selected links.",
		`{"kind":"record","record_id_or_key":"1","link_ids":[1.5]}`:      "has invalid selected links.",
		`{"kind":"record","record_id_or_key":"1","link_ids":"1"}`:        "has invalid selected links.",
		`{"kind":"record","record_id_or_key":"1","link_ids":[1e300, 1]}`: "has invalid selected links.",
	} {
		_, err := resume(&text)
		wantError[*domain.ValidationError](t, err, message)
	}
	_, err = e.ResumeRequest(t.Context(), 0)
	wantError[*domain.ValidationError](t, err, "Download id must be at least 1.")
	_, err = e.ResumeRequest(t.Context(), 999)
	wantError[*domain.NotFoundError](t, err, "Download not found: 999")
}

func TestLogStaysInTheLogsFolder(t *testing.T) {
	t.Parallel()
	e := setup(t)
	outside := filepath.Join(e.dir, "outside.log")
	if err := os.WriteFile(outside, []byte("private"), 0o666); err != nil {
		t.Fatal(err)
	}
	id := e.addDownload(e.recordID, e.links[0], "failed")
	_, err := e.Log(t.Context(), id)
	wantError[*domain.NotFoundError](t, err, fmt.Sprintf("Download log not found: %d", id))
	for _, path := range []string{outside, filepath.Join(e.settings.LogsDir, "..", "outside.log")} {
		e.write(func(ctx context.Context, tx *store.Tx) error { return tx.SetDownloadLogPath(ctx, id, path) })
		_, err = e.Log(t.Context(), id)
		wantError[*domain.ValidationError](t, err, "has an invalid log path.")
	}
}

func TestDownloadGoesOnWithoutItsLog(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.script(map[string]megatest.Reply{url(1): {Stdout: "one\ntwo\n"}})
	if err := os.MkdirAll(filepath.Join(e.settings.LogsDir, "downloads", "download_1.log"), 0o777); err != nil {
		t.Fatal(err)
	}
	var live strings.Builder
	result := e.download(Request{Record: e.record, Types: new("mp4")}, Hooks{Output: func(chunk string) { live.WriteString(chunk) }})
	equal(t, "status", result.Status, "completed")
	if text := live.String(); !strings.HasPrefix(text, "Could not write the download log: ") || !strings.HasSuffix(text, "\none\ntwo\n") {
		t.Errorf("live output is %q", text)
	}
}

func TestJobValues(t *testing.T) {
	t.Parallel()
	request := Request{Record: "7", Output: filepath.FromSlash("a//b/"), LinkIDs: []int64{3, 1}}
	output, err := json.Marshal(filepath.Join("a", "b"))
	if err != nil {
		t.Fatal(err)
	}
	for want, value := range map[string]any{
		`{"record_id_or_key":"7"}`: request.Target(),
		`{"include_par2":false,"types":null,"output":` + string(output) + `,"only_undownloaded":false,"link_ids":[3,1]}`: request.Options(),
		`{"include_par2":false,"types":null,"output":null,"only_undownloaded":false,"link_ids":null}`:                    Request{}.Options(),
		`{"actor_id":4}`: ActorRequest{ActorID: 4}.Target(),
		`{"count":3,"include_par2":true,"types":"mp4","output":null}`: ActorRequest{Count: 3, IncludePar2: true, Types: new("mp4")}.Options(),
	} {
		got, err := json.Marshal(value)
		if err != nil || string(got) != want {
			t.Errorf("got  %s, %v\nwant %s", got, err, want)
		}
	}
}

func TestAccount(t *testing.T) {
	t.Parallel()
	e := setup(t)
	status, err := e.AccountStatus(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "login", status.Login, domain.MegaLoginStatus{LoggedIn: true, Message: "Account: test\n"})
	for name, command := range map[string]domain.MegaCommandStatus{
		"mega-get": status.MegaGet, "mega-whoami": status.MegaWhoami, "mega-login": status.MegaLogin, "mega-logout": status.MegaLogout,
	} {
		if command.Configured != e.fake.Command(name) || !command.Available || !strings.HasPrefix(*command.Resolved, command.Configured) || command.Message != *command.Resolved {
			t.Errorf("%s: %+v", name, command)
		}
	}
	e.fake.Calls()

	if _, err = e.Login(t.Context(), " user@example.com ", " pass word ", " 123456 "); err != nil {
		t.Error(err)
	}
	if _, err = e.Login(t.Context(), "user@example.com", "x", " "); err != nil {
		t.Error(err)
	}
	if _, err = e.Logout(t.Context()); err != nil {
		t.Error(err)
	}
	equal(t, "calls", e.fake.Calls(), [][]string{
		{"login", "--auth-code=123456", "--", "user@example.com", " pass word "}, {"whoami"},
		{"login", "--", "user@example.com", "x"}, {"whoami"},
		{"logout"}, {"whoami"},
	})

	_, err = e.Login(t.Context(), " ", "x", "")
	wantError[*domain.ValidationError](t, err, "MEGA email is required.")
	_, err = e.Login(t.Context(), "user@example.com", "", "")
	wantError[*domain.ValidationError](t, err, "MEGA password is required.")

	e.fake.SetScript(megatest.Script{Login: megatest.Reply{Stderr: "wrong: synthetic-pass", Exit: 9}, Logout: megatest.Reply{Exit: 4}})
	_, err = e.Login(t.Context(), "user@example.com", "synthetic-pass", "")
	wantError[*domain.ExternalToolError](t, err, "wrong: <redacted>")
	_, err = e.Logout(t.Context())
	wantError[*domain.ExternalToolError](t, err, "mega-logout failed with exit code 4.")

	e.settings.MegaWhoami = filepath.Join(e.dir, "missing")
	e.saveSettings()
	status, err = e.AccountStatus(t.Context())
	equal(t, "error", err, nil)
	equal(t, "login", status.Login, domain.MegaLoginStatus{ExitCode: 1, Message: "Skipped because mega-whoami is unavailable."})
	equal(t, "command", status.MegaWhoami, domain.MegaCommandStatus{
		Configured: e.settings.MegaWhoami, Message: "MEGAcmd executable not found: " + e.settings.MegaWhoami,
	})
	equal(t, "folder of a container", persistenceFolder("/root") == "/root", runtime.GOOS != "windows")
	equal(t, "folder", persistenceFolder(e.dir), filepath.Join(e.dir, ".megaCmd"))
}
