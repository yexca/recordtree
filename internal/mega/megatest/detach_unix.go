//go:build unix

package megatest

import (
	"os/exec"
	"syscall"
)

// detach starts a process in a session of its own, as MEGAcmd starts its server.
func detach(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
