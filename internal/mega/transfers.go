package mega

import (
	"context"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/yexca/recordtree/internal/domain"
)

// The exit codes of mega-get that need an answer other than "the link failed".
const (
	// ExitExists means that MEGAcmd's server already has a transfer to the same file.
	ExitExists = 12
	// ExitQuota means that the transfer quota is used up, so the transfer did not start.
	ExitQuota = 17
)

const (
	// exitNoTransfer is the exit code of mega-transfers for a transfer that has ended.
	exitNoTransfer = 53
	// transfersLimit is the length of the list of transfers in characters.
	transfersLimit = 1 << 24
	// transfersPerCommand keeps a command line short enough for Windows.
	transfersPerCommand = 500
	// pausedState is the state of a transfer that MEGAcmd keeps without receiving data.
	pausedState = "PAUSED"
)

// Transfers lists, pauses, and resumes the downloads of MEGAcmd's server, which go on when the
// mega-get that started them ends. Every change names its transfers, because the user may have
// downloads of their own there.
type Transfers struct{ executable string }

// Transfer is a download that MEGAcmd's server has not finished.
type Transfer struct {
	tag         string
	Paused      bool
	Progress    string // Such as "12.34% of 1.20 GB".
	Destination string // Path of the file to be, in the form that MEGAcmd prints.
}

// FindTransfers finds the mega-transfers command in the folder of mega-get. A command that does
// not exist is an ExternalToolError.
func FindTransfers(megaGet string) (*Transfers, error) {
	path, err := FindExecutable(megaGet)
	if err != nil {
		return nil, err
	}
	path, err = FindExecutable(filepath.Join(filepath.Dir(path), "mega-transfers"))
	if err != nil {
		return nil, err
	}
	return &Transfers{executable: path}, nil
}

// List returns the unfinished downloads. quota reports whether MEGAcmd waits for transfer quota.
func (t *Transfers) List(ctx context.Context) (transfers []Transfer, quota bool, err error) {
	result, err := t.run(ctx, []string{
		// MEGAcmd lists ten transfers unless it gets another number.
		"--only-downloads", "--limit=100000", "--output-cols=TAG,STATE,PROGRESS,DESTINYPATH", "--col-separator=:",
	})
	if err != nil {
		return nil, false, err
	}
	if result.ExitCode != 0 {
		return nil, false, &domain.ExternalToolError{Message: "mega-transfers failed: " + strings.TrimSpace(result.Stderr)}
	}
	for line := range strings.Lines(result.Stdout) {
		// Only the last column can contain the separator. Other lines are a header or a notice.
		columns := strings.SplitN(strings.TrimSuffix(line, "\n"), ":", 4)
		if len(columns) < 4 || !isTag(columns[0]) {
			continue
		}
		transfers = append(transfers, Transfer{
			tag: columns[0], Paused: columns[1] == pausedState,
			Progress: strings.Join(strings.Fields(columns[2]), " "), Destination: columns[3],
		})
	}
	return transfers, IsQuotaNotice(result.Stderr), nil
}

func isTag(text string) bool {
	return text != "" && !strings.ContainsFunc(text, func(char rune) bool { return char < '0' || char > '9' })
}

// Pause stops transfers. MEGAcmd keeps what they received so far for Resume, also when its server
// starts again. Cancelling them would delete it.
func (t *Transfers) Pause(ctx context.Context, transfers []Transfer) error {
	return t.change(ctx, "-p", transfers)
}

// Resume lets paused transfers go on.
func (t *Transfers) Resume(ctx context.Context, transfers []Transfer) error {
	return t.change(ctx, "-r", transfers)
}

// change applies an option of mega-transfers to transfers. One that ended in the meantime is fine.
func (t *Transfers) change(ctx context.Context, option string, transfers []Transfer) error {
	for part := range slices.Chunk(transfers, transfersPerCommand) {
		arguments := []string{option}
		for _, transfer := range part {
			arguments = append(arguments, transfer.tag)
		}
		result, err := t.run(ctx, arguments)
		if err != nil {
			return err
		}
		if result.ExitCode != 0 && result.ExitCode != exitNoTransfer {
			return &domain.ExternalToolError{Message: "mega-transfers failed: " + strings.TrimSpace(result.Stderr)}
		}
	}
	return nil
}

func (t *Transfers) run(ctx context.Context, arguments []string) (domain.MegaCommandResult, error) {
	return run(ctx, invocation{executable: t.executable, arguments: arguments, timeout: commandTimeout, limit: transfersLimit})
}

// IsQuotaNotice reports whether a text of MEGAcmd says that the transfer quota is used up. MEGAcmd
// tells every running command once, and each command that starts while it waits for quota.
func IsQuotaNotice(text string) bool { return strings.Contains(text, "Transfer quota exceeded") }

var progress = regexp.MustCompile(`\(\d+/\d+ [KM]B: *[\d.]+ %\)`)

// FindProgress returns the last progress in a text of MEGAcmd, such as "(12/34 MB:  35.29 %)", or
// "" when there is none. It changes when data arrives.
func FindProgress(text string) string {
	if all := progress.FindAllString(text, -1); len(all) > 0 {
		return all[len(all)-1]
	}
	return ""
}
