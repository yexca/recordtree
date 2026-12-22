// Package cli is the command line interface.
package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/yexca/recordtree/internal/app"
	"github.com/yexca/recordtree/internal/domain"
)

// Exit codes. Scripts depend on them.
const (
	exitFault       = 1 // Also when the user leaves a prompt.
	exitInvalid     = 2 // A wrong command line, configuration, or value.
	exitNotFound    = 3
	exitUnhealthy   = 4 // doctor found a problem.
	exitBlocked     = 5 // A check kept a download from starting.
	exitFailed      = 10
	exitInterrupted = 130 // Ctrl+C, as shells report it.
)

// Program is the program with its surroundings.
type Program struct {
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	Version string // For --version.
	WebUI   fs.FS  // The built frontend, or nil.

	app   *app.App
	input *bufio.Reader
	pick  func(ctx context.Context) (path string, err error)
}

var (
	// errAborted means that the user left a prompt.
	errAborted = errors.New("Aborted.")
	// errNoPicker means that no file picker can open.
	errNoPicker = errors.New("no file picker is available")
)

// exitCode is an error that is already on the screen.
type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit code %d", int(e)) }

// Run carries out a command line without the name of the program and returns the exit code. The end
// of ctx interrupts it.
func (p *Program) Run(ctx context.Context, arguments []string) (code int) {
	p.app, p.input = app.New(), bufio.NewReader(p.Stdin)
	if p.pick == nil {
		p.pick = openPicker
	}
	defer func() {
		if err := p.app.Close(); err != nil && code == 0 {
			fmt.Fprintf(p.Stderr, "Error: %v\n", err)
			code = exitFault
		}
	}()

	root := p.rootCommand()
	running := false // Whether the command line was correct.
	root.PersistentPreRun = func(*cobra.Command, []string) { running = true }
	root.SetArgs(acceptSingleDash(arguments))
	command, err := root.ExecuteContextC(ctx)
	if err == nil {
		return 0
	}
	if code, ok := errors.AsType[exitCode](err); ok {
		return int(code)
	}
	if !running {
		fmt.Fprintf(p.Stderr, "Error: %v\nRun '%s --help' for usage.\n", err, command.CommandPath())
		return exitInvalid
	}
	return p.report(ctx, err)
}

// report shows an error and returns its exit code.
func (p *Program) report(ctx context.Context, err error) int {
	if errors.Is(err, errAborted) {
		fmt.Fprintln(p.Stderr, errAborted)
		return exitFault
	}
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		fmt.Fprintln(p.Stderr, "Interrupted.")
		return exitInterrupted
	}
	fmt.Fprintf(p.Stderr, "Error: %v\n", err)
	if _, ok := errors.AsType[*domain.ConfigError](err); ok {
		return exitInvalid
	}
	if _, ok := errors.AsType[*domain.ValidationError](err); ok {
		return exitInvalid
	}
	if _, ok := errors.AsType[*domain.NotFoundError](err); ok {
		return exitNotFound
	}
	if domain.IsUserError(err) {
		return exitFailed
	}
	return exitFault
}

// acceptSingleDash makes -actor of the download command mean --actor. The flag library would read
// it as five one-letter flags.
func acceptSingleDash(arguments []string) []string {
	arguments = slices.Clone(arguments)
	if len(arguments) == 0 || arguments[0] != "download" {
		return arguments
	}
	for i, argument := range arguments {
		if argument == "--" {
			break
		}
		if argument == "-actor" || strings.HasPrefix(argument, "-actor=") {
			arguments[i] = "-" + argument
		}
	}
	return arguments
}

func (p *Program) rootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:           "recordtree",
		Short:         "Local SQLite-backed Record Tree downloader.",
		Version:       p.Version,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(command *cobra.Command, _ []string) error {
			if err := command.Help(); err != nil {
				return err
			}
			return exitCode(exitInvalid)
		},
	}
	root.SetIn(p.input)
	root.SetOut(p.Stdout)
	root.SetErr(p.Stderr)
	root.CompletionOptions.HiddenDefaultCmd = true
	cobra.EnableCommandSorting = false
	root.AddCommand(
		p.initCommand(), p.doctorCommand(), p.importCommand(), p.statsCommand(),
		p.searchActorCommand(), p.actorRecordsCommand(), p.searchTitleCommand(), p.searchSourceCommand(), p.searchDateCommand(),
		p.listUndownloadedCommand(), p.infoCommand(), p.downloadCommand(), p.serveCommand(),
	)
	return root
}

// integer is a flag with the number format that the API accepts, too.
type integer struct{ value *int64 }

func (i integer) String() string {
	if i.value == nil { // The flag library asks a zero value.
		return ""
	}
	return fmt.Sprint(*i.value)
}
func (integer) Type() string { return "int" }

func (i integer) Set(text string) error {
	value, ok := domain.ParseInteger(text)
	if !ok {
		return errors.New("it must be an integer")
	}
	*i.value = value
	return nil
}

func integerFlag(flags *pflag.FlagSet, name string, value int64, usage string) *int64 {
	flags.Var(integer{&value}, name, usage)
	return &value
}

func limitFlag(command *cobra.Command) *int64 {
	return integerFlag(command.Flags(), "limit", app.DefaultLimit, "Most rows to show")
}

// oneID accepts exactly one argument, which must be a whole number.
func oneID(command *cobra.Command, arguments []string) error {
	if err := cobra.ExactArgs(1)(command, arguments); err != nil {
		return err
	}
	if _, ok := domain.ParseInteger(arguments[0]); !ok {
		return fmt.Errorf("invalid argument %q: it must be an integer", arguments[0])
	}
	return nil
}
