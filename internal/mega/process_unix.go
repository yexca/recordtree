//go:build unix

package mega

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// runWithChildren runs a command and stops it with its children when its context ends. The children
// share the process group of the command. MEGAcmd's server leaves it, so it keeps running for the
// other downloads.
func runWithChildren(command *exec.Cmd) error {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	return command.Run()
}

// exitCode returns the exit code of an ended process, or the negative number of the signal that
// ended it.
func exitCode(state *os.ProcessState) int64 {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return -int64(status.Signal())
	}
	return int64(state.ExitCode())
}
