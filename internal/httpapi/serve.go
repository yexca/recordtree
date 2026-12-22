package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/yexca/recordtree/internal/app"
	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/jobs"
)

// stopTime is how long running work gets to end. Stopping a transfer in MEGAcmd takes up to about
// 12 seconds. A container needs a longer grace period than this; Docker's default is 10 seconds.
const stopTime = 15 * time.Second

// Serve prepares the library and answers requests on listener until ctx ends. Then it accepts no
// more jobs, ends the running ones, which records their downloads as interrupted, and returns when
// they and the open requests have ended, or after a deadline with an error. webUI may be nil.
//
// A configuration or database that cannot be used does not keep the server from starting, because
// the WebUI shows the problem.
func Serve(ctx context.Context, service *app.App, listener net.Listener, webUI fs.FS) error {
	defer listener.Close()
	if _, err := service.Init(ctx); domain.IsUserError(err) {
		slog.Error("the library is not available", "error", err)
	} else if err != nil {
		return err
	}
	limit, _ := service.DownloadConcurrency() // An error was reported above.
	manager, err := jobs.New(limit)
	if err != nil {
		return err
	}
	// Reading and writing have no time limit: an upload can be large, and an event stream lasts as
	// long as its job.
	server := &http.Server{Handler: New(service, manager, webUI), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	ended := make(chan error, 1)
	go func() { ended <- server.Serve(listener) }()
	select {
	case err = <-ended:
		err = fmt.Errorf("serve requests: %w", err)
	case <-ctx.Done():
	}

	deadline, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTime)
	defer cancel()
	// Event streams end with their job, so the jobs come first.
	if stopErr := manager.Shutdown(deadline); stopErr != nil {
		err = errors.Join(err, fmt.Errorf("a job did not stop in time: %w", stopErr))
	}
	if stopErr := server.Shutdown(deadline); stopErr != nil {
		err = errors.Join(err, fmt.Errorf("a request did not end in time: %w", stopErr), server.Close())
	}
	return err
}
