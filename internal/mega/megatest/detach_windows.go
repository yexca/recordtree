package megatest

import "os/exec"

// detach does nothing: on Windows MEGAcmd starts its server as an ordinary child process.
func detach(*exec.Cmd) {}
