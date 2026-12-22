package transfer

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/mega"
)

// folderPrefix starts the name of the folder that a link uses while it downloads.
const folderPrefix = ".recordtree-"

// timing is how long a fetch waits for MEGAcmd's server. Tests shorten it.
type timing struct {
	poll   time.Duration // Between two lists of transfers.
	settle time.Duration // For a transfer to appear after mega-get ended.
	stop   time.Duration // For stopping a transfer, including settle.
	ticks  func() (ticks <-chan time.Time, stop func())
}

func newTiming() timing {
	return timing{poll: 500 * time.Millisecond, settle: 3 * time.Second, stop: 10 * time.Second, ticks: func() (<-chan time.Time, func()) {
		ticker := time.NewTicker(checkInterval)
		return ticker.C, ticker.Stop
	}}
}

// fetch downloads one link. MEGAcmd's server does the work, and the only thing that links one of
// its transfers to a mega-get is where the file goes. So each link downloads into a folder of its
// own inside the output folder, and its files move to the output folder when they are complete.
type fetch struct {
	timing    timing
	megaGet   string
	link      domain.DownloadLink
	output    string // Folder of the finished files.
	folder    string // Folder of this link. It is the same for every attempt.
	write     func(chunk string)
	transfers *mega.Transfers // nil without the command mega-transfers.
	problem   error           // Why there is no mega-transfers.
	seeds     []string        // Names of the files that seed added.
	unended   bool            // MEGAcmd may still have a transfer after the attempt.
	folders   *sync.Map       // Service.folders.
	watch     watch
}

func (s *Service) newFetch(megaGet string, link domain.DownloadLink, output string, write func(chunk string)) *fetch {
	f := &fetch{
		timing: s.timing, megaGet: megaGet, link: link, output: output, write: write, folders: &s.folders,
		folder: linkFolder(output, link.MegaURL),
	}
	f.transfers, f.problem = mega.FindTransfers(megaGet)
	return f
}

// linkFolder returns the folder that a link uses while it downloads into output.
func linkFolder(output, link string) string {
	hash := sha256.Sum256([]byte(output + "\x00" + link))
	return filepath.Join(output, fmt.Sprintf("%s%x", folderPrefix, hash[:8]))
}

// run downloads the link and returns what mega-get said. A transfer that stops before its end is an
// interruption error. Everything that arrived stays for the next attempt.
func (f *fetch) run(ctx context.Context) (domain.MegaCommandResult, error) {
	if err := mega.CheckLink(f.link.MegaURL); err != nil {
		return f.fail(err.Error()), nil
	}
	release, err := f.lock(ctx)
	if err != nil {
		return domain.MegaCommandResult{}, stopped
	}
	defer release()
	err = os.Mkdir(f.folder, 0o777)
	resumed := errors.Is(err, os.ErrExist)
	if err != nil && !resumed {
		return f.fail("Could not create the folder for the download: " + err.Error()), nil
	}
	f.seed()

	result, err := f.transfer(ctx, resumed)
	f.removeSeeds()
	if err != nil {
		if !f.unended {
			os.Remove(f.folder) // Fails unless it is empty.
		}
		if _, interrupted := errors.AsType[interruption](err); interrupted {
			return domain.MegaCommandResult{}, err
		}
		return f.fail(err.Error()), nil
	}
	if err := f.place(f.folder, f.output); err != nil {
		return f.fail(fmt.Sprintf("Could not move the downloaded files from %s: %v. Download the link again to move them.", f.folder, err)), nil
	}
	f.clean(f.folder, result.ExitCode == 0)
	return result, nil
}

// fail returns the result of a link that failed without MEGAcmd.
func (f *fetch) fail(message string) domain.MegaCommandResult {
	f.write(message + "\n")
	return domain.MegaCommandResult{ExitCode: 1, Stderr: message}
}

// lock waits until no other download in this process uses the folder.
func (f *fetch) lock(ctx context.Context) (release func(), err error) {
	value, _ := f.folders.LoadOrStore(f.folder, make(chan struct{}, 1))
	lock := value.(chan struct{})
	release = func() { <-lock }
	select {
	case lock <- struct{}{}:
		return release, nil
	default:
	}
	f.write("Waiting for another download of the same link.\n")
	select {
	case lock <- struct{}{}:
		return release, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// transfer runs mega-get, after what is left of an earlier attempt, and stops the transfer when ctx
// ends or no data arrives.
func (f *fetch) transfer(ctx context.Context, resumed bool) (domain.MegaCommandResult, error) {
	watched, stop := context.WithCancelCause(ctx)
	ticks, stopTicks := f.timing.ticks()
	var watching sync.WaitGroup
	watching.Go(func() { f.watch.run(watched, ticks, f.folder, stop) })
	defer func() {
		stop(nil)
		watching.Wait()
		stopTicks()
	}()

	var result domain.MegaCommandResult
	var err error
	if resumed {
		err = f.finishEarlier(watched)
	}
	if err == nil {
		result, err = mega.Get(watched, f.megaGet, f.link.MegaURL, f.folder, func(chunk string) {
			f.watch.hear(chunk)
			f.write(f.hideFolder(chunk))
		})
	}
	switch {
	case err == nil && result.ExitCode == mega.ExitQuota: // The transfer did not start.
		f.write(quotaUsed.Error() + "\n")
		return result, quotaUsed
	case err == nil:
		if result.ExitCode == mega.ExitExists {
			f.write("MEGAcmd still runs an earlier transfer of this link. Download the link again when that has finished.\n")
		}
		result.Stdout, result.Stderr = f.hideFolder(result.Stdout), f.hideFolder(result.Stderr)
		return result, nil
	case watched.Err() == nil:
		return result, err
	}
	reason, ok := errors.AsType[interruption](context.Cause(watched))
	if ok {
		f.write(reason.Error() + "\n")
	} else {
		reason = stopped
	}
	f.stop(ctx)
	return result, reason
}

// hideFolder removes the folder of the link from a text, which leaves the paths where the files end.
func (f *fetch) hideFolder(text string) string {
	name := filepath.Base(f.folder)
	return strings.NewReplacer("/"+name, "", `\`+name, "").Replace(text)
}

// list returns the unfinished transfers of the link.
func (f *fetch) list(ctx context.Context) (transfers []mega.Transfer, quota bool, err error) {
	transfers, quota, err = f.transfers.List(ctx)
	name := filepath.Base(f.folder)
	return slices.DeleteFunc(transfers, func(t mega.Transfer) bool { return !strings.Contains(t.Destination, name) }), quota, err
}

// finishEarlier resumes the transfers that an earlier attempt left in MEGAcmd and waits for their
// end. A second mega-get for the same file would fail. The error is that of ctx.
func (f *fetch) finishEarlier(ctx context.Context) error {
	if f.transfers == nil {
		return ctx.Err()
	}
	progress := ""
	for first := true; ; first = false {
		transfers, quota, err := f.list(ctx)
		if err == nil && first {
			paused := slices.DeleteFunc(slices.Clone(transfers), func(t mega.Transfer) bool { return !t.Paused })
			err = f.transfers.Resume(ctx, paused)
		}
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil: // mega-get tells whether the transfer is still there.
			f.write("Could not look for an earlier transfer of this link in MEGAcmd: " + err.Error() + "\n")
			return nil
		case len(transfers) == 0:
			return nil
		case first:
			f.write("Continuing the earlier transfer of this link in MEGAcmd.\n")
		}
		if quota {
			f.watch.noticeQuota()
		}
		current := transfers[0].Progress
		if len(transfers) > 1 {
			current = fmt.Sprintf("%d files left, %s", len(transfers), current)
		}
		if current != progress {
			progress = current
			f.watch.report(progress)
			f.write(progress + "\n")
		}
		sleep(ctx, f.timing.poll)
	}
}

// stop pauses the transfers of the link, which would go on without mega-get. The next attempt
// resumes them; cancelling them would delete what they received.
func (f *fetch) stop(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), f.timing.stop)
	defer cancel()
	f.unended = true
	err := f.problem
	for begin := time.Now(); err == nil; sleep(ctx, f.timing.poll) {
		var transfers []mega.Transfer
		if transfers, _, err = f.list(ctx); err != nil {
			break
		}
		found := len(transfers) > 0
		running := slices.DeleteFunc(transfers, func(t mega.Transfer) bool { return t.Paused })
		switch {
		case len(running) > 0:
			err = f.transfers.Pause(ctx, running)
		case found:
			return
		case time.Since(begin) >= f.timing.settle:
			f.unended = false
			f.write("MEGAcmd has no transfer for this link. If it still starts one, that transfer continues in MEGAcmd.\n")
			return
		}
	}
	f.write("Could not stop the transfer, so it may continue in MEGAcmd: " + err.Error() + "\n")
}

func sleep(ctx context.Context, duration time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(duration):
	}
}
