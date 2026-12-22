package transfer

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/yexca/recordtree/internal/mega"
)

const (
	// checkInterval is the time between two looks at the data that arrived.
	checkInterval = 10 * time.Second
	// quotaLimit is how long no data may arrive after MEGAcmd said that the transfer quota is used
	// up. The message alone does not decide, because it can be about another transfer.
	quotaLimit = time.Minute
	// stallLimit is how long no data may arrive otherwise. The message of stalled names it.
	stallLimit = 15 * time.Minute
)

// interruption is why a download stopped before it was finished, as the user reads it.
type interruption string

func (i interruption) Error() string { return string(i) }

const (
	stopped   interruption = "Interrupted before it finished; resume to continue the same MEGAcmd download."
	quotaUsed interruption = "Interrupted because the MEGA transfer quota is used up; resume when MEGA grants new quota to continue the same MEGAcmd download."
	stalled   interruption = "Interrupted because no data arrived for 15 minutes; resume to continue the same MEGAcmd download."
)

// watch notices when a transfer waits in vain. MEGAcmd itself waits without limit. It counts looks
// instead of reading the clock, so the time that a computer sleeps does not count.
type watch struct {
	mutex    sync.Mutex
	progress string        // What MEGAcmd said last about the data that arrived.
	notice   bool          // MEGAcmd said that the transfer quota is used up,
	since    time.Duration // this long ago.
	seen     string        // What the last look found.
	idle     time.Duration // How long that has not changed.
}

// hear takes note of what MEGAcmd writes.
func (w *watch) hear(text string) {
	if progress := mega.FindProgress(text); progress != "" {
		w.report(progress)
	}
	if mega.IsQuotaNotice(text) {
		w.noticeQuota()
	}
}

func (w *watch) report(progress string) {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	w.progress = progress
}

func (w *watch) noticeQuota() {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	w.notice, w.since = true, 0
}

// look is called once per checkInterval with a description of the files. It returns the reason to
// stop the transfer, or nil.
func (w *watch) look(files string) error {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	w.since += checkInterval
	w.idle += checkInterval
	if seen := files + w.progress; seen != w.seen {
		w.seen, w.idle = seen, 0
		if w.since > quotaLimit {
			w.notice = false // Data still arrives, so the message was about another transfer.
		}
	}
	switch {
	case w.notice && w.idle >= quotaLimit:
		return quotaUsed
	case w.idle >= stallLimit:
		return stalled
	}
	return nil
}

// run looks at a folder at every tick until ctx ends or there is a reason to stop.
func (w *watch) run(ctx context.Context, ticks <-chan time.Time, folder string, stop context.CancelCauseFunc) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			if err := w.look(describeFiles(folder)); err != nil {
				stop(err)
				return
			}
		}
	}
}

// describeFiles returns a text that changes when a file in a folder grows or appears.
func describeFiles(folder string) string {
	var count, size int64
	filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil // What cannot be read counts as unchanged.
		}
		count++
		// The size in a directory entry of Windows is old while another program writes the file.
		if info, err := os.Lstat(path); err == nil {
			size += info.Size()
		}
		return nil
	})
	return fmt.Sprint(count, " files, ", size, " bytes ")
}
