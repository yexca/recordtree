// Command recordtree searches a Record Tree library and downloads its MEGA links.
package main

import (
	"context"
	"io/fs"
	"os"
	"os/signal"
	"syscall"

	"github.com/yexca/recordtree/internal/cli"
)

// version is the version of RecordTree. The Release workflow compares it with the tag.
const version = "0.1.0"

// webUI is the built frontend. It stays nil without the build tag webui.
var webUI fs.FS

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop) // A second Ctrl+C ends the program at once.
	program := cli.Program{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Version: version, WebUI: webUI}
	os.Exit(program.Run(ctx, os.Args[1:]))
}
