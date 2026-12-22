// Package mega runs MEGAcmd. It is the only package that starts processes. A link comes from the
// workbook and is not trusted, so an argument either reaches MEGAcmd exactly as given or the
// command does not run.
package mega

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
)

const (
	// commandTimeout ends every command except a download.
	commandTimeout = 30 * time.Second
	// pipeDelay is how long the output may stay open after a command ended. On Windows MEGAcmd's
	// server inherits the output of the command that started it and never closes it.
	pipeDelay = 2 * time.Second
)

// FindExecutable returns the absolute path of a configured MEGAcmd command, which is a name on
// PATH or a path. A command that does not exist is an ExternalToolError.
func FindExecutable(configured string) (string, error) {
	path, err := exec.LookPath(configured)
	if err == nil || errors.Is(err, exec.ErrDot) { // A command in the working directory is allowed.
		return filepath.Abs(path)
	}
	path, err = config.AbsolutePath(configured)
	if err == nil && isFile(path) {
		return path, nil
	}
	return "", &domain.ExternalToolError{Message: "MEGAcmd executable not found: " + configured}
}

// CheckLogin asks mega-whoami whether an account is logged in.
func CheckLogin(ctx context.Context, megaWhoami string) (domain.MegaLoginStatus, error) {
	result, err := run(ctx, invocation{executable: megaWhoami, timeout: commandTimeout})
	if err != nil {
		return domain.MegaLoginStatus{}, err
	}
	message := CombineOutput(result)
	if message == "" {
		message = fmt.Sprintf("exit_code=%d", result.ExitCode)
	}
	return domain.MegaLoginStatus{LoggedIn: result.ExitCode == 0, ExitCode: result.ExitCode, Message: message}, nil
}

// Login logs in to an account. authCode is the code of two-factor authentication, or empty. The
// result does not contain the password.
func Login(ctx context.Context, megaLogin, email, password, authCode string) (domain.MegaCommandResult, error) {
	arguments := []string{email, password}
	if authCode != "" {
		arguments = append(arguments, "--auth-code="+authCode)
	}
	return run(ctx, invocation{executable: megaLogin, arguments: arguments, timeout: commandTimeout, hide: password})
}

// Logout logs out of the account.
func Logout(ctx context.Context, megaLogout string) (domain.MegaCommandResult, error) {
	return run(ctx, invocation{executable: megaLogout, timeout: commandTimeout})
}

// Get downloads a link into a folder and waits as long as that takes. output receives the text
// that MEGAcmd writes while it runs, one call at a time; it may be nil. A link that MEGAcmd would
// not read as one link is a ValidationError.
func Get(ctx context.Context, megaGet, link, outputDir string, output func(chunk string)) (domain.MegaCommandResult, error) {
	if err := checkLink(link); err != nil {
		return domain.MegaCommandResult{}, err
	}
	return run(ctx, invocation{executable: megaGet, arguments: []string{link, outputDir}, output: output})
}

// CombineOutput joins what a command wrote to both of its outputs.
func CombineOutput(result domain.MegaCommandResult) string {
	if result.Stdout == "" || result.Stderr == "" {
		return result.Stdout + result.Stderr
	}
	return result.Stdout + "\n" + result.Stderr
}

// checkLink refuses a link that changes the command it is part of. MEGAcmd joins its arguments into
// one line and splits it again at quotes, with no way to escape one, so a quoted link could add
// arguments such as another output folder.
func checkLink(link string) error {
	switch {
	case strings.Contains(link, `"`):
		return &domain.ValidationError{
			Message: "The MEGA link contains a double quote, which MEGAcmd cannot receive as part of a link. " +
				"Correct the link in the workbook and import it again.",
		}
	case strings.HasPrefix(strings.TrimSpace(link), "-"):
		return &domain.ValidationError{
			Message: "The MEGA link starts with a hyphen, which MEGAcmd reads as an option. " +
				"Correct the link in the workbook and import it again.",
		}
	}
	return nil
}

// invocation is one run of a MEGAcmd command.
type invocation struct {
	executable string
	arguments  []string
	timeout    time.Duration // 0 waits without limit.
	hide       string        // Text to remove from the result.
	output     func(chunk string)
}

// run runs a command to its end. A command that fails, does not start, or takes too long is a
// result with a nonzero exit code. An error means that the command was refused or that ctx is done;
// ending ctx stops the command and the processes it started.
func run(ctx context.Context, i invocation) (domain.MegaCommandResult, error) {
	path, err := FindExecutable(i.executable)
	if err != nil {
		return domain.MegaCommandResult{}, err
	}
	arguments := i.arguments
	if runtime.GOOS == "windows" {
		if path, arguments, err = windowsCommand(path, arguments); err != nil {
			return domain.MegaCommandResult{}, err
		}
	}

	limited := ctx
	if i.timeout > 0 {
		var cancel context.CancelFunc
		limited, cancel = context.WithTimeout(ctx, i.timeout)
		defer cancel()
	}
	var forwarding sync.Mutex
	forward := func(chunk string) {
		if i.output != nil {
			forwarding.Lock()
			defer forwarding.Unlock()
			i.output(chunk)
		}
	}
	// Keeping the length of the hidden text on top finds it even where the result is cut off.
	keep := outputLimit + 1 + utf8.RuneCountInString(i.hide)
	stdout, stderr := &textStream{forward: forward, keep: keep}, &textStream{forward: forward, keep: keep}
	command := exec.CommandContext(limited, path, arguments...)
	command.Stdout, command.Stderr = stdout, stderr
	command.WaitDelay = pipeDelay
	err = runWithChildren(command)
	stdout.finish()
	stderr.finish()

	result := domain.MegaCommandResult{Stdout: summarize(stdout, i.hide), Stderr: summarize(stderr, i.hide)}
	ended := command.ProcessState != nil
	switch {
	case ended && command.ProcessState.Success(): // Even when ctx ended at the same moment.
	case ctx.Err() != nil:
		return domain.MegaCommandResult{}, ctx.Err()
	case limited.Err() != nil:
		result.ExitCode = 1
		result.Stderr = fmt.Sprintf("Command timed out after %d seconds.", int(i.timeout.Seconds()))
	case ended:
		result.ExitCode = exitCode(command.ProcessState)
	default: // The error names the program, but not its arguments.
		result = domain.MegaCommandResult{ExitCode: 1, Stderr: truncate(err.Error())}
	}
	return result, nil
}

func summarize(stream *textStream, hide string) string {
	text := string(stream.kept)
	if hide != "" {
		text = strings.ReplaceAll(text, hide, "<redacted>")
	}
	return truncate(text)
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
