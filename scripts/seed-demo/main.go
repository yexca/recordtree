// Command seed-demo creates a throwaway library with invented records and can serve the WebUI on it.
//
//	go run ./scripts/seed-demo --reset --serve
//
// The demo lives in a folder of its own with its own configuration and database, and its links point
// at example.invalid. A stand-in takes the place of MEGAcmd, so an account is always logged in and a
// download ends at once without a file.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/yexca/recordtree/internal/cli"
	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/mega/megatest"
)

const (
	// workbookName is the workbook that the library is imported from. It also marks a folder as a demo.
	workbookName = "demo-records.xlsx"
	// megaFolder holds the stand-in for MEGAcmd.
	megaFolder = "megacmd"
)

func main() {
	if strings.HasPrefix(filepath.Base(os.Args[0]), "mega-") {
		megatest.Program() // This is a copy that installMega made.
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop)
	code, err := run(ctx, os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		code = 1
	}
	os.Exit(code)
}

func run(ctx context.Context, arguments []string) (code int, err error) {
	flags := flag.NewFlagSet("seed-demo", flag.ExitOnError)
	root := flags.String("root", "demo", "`folder` of the demo")
	records := flags.Int("records", 600, "number of records")
	seed := flags.Uint64("seed", 7, "random seed; the same one gives the same library")
	reset := flags.Bool("reset", false, "delete the demo first")
	serve := flags.Bool("serve", false, "serve the WebUI on the demo afterwards")
	port := flags.Int("port", 7648, "port for --serve")
	flags.Parse(arguments)

	repository, err := os.Getwd()
	if err != nil {
		return 0, err
	}
	if err := enter(repository, *root, *reset); err != nil {
		return 0, err
	}
	// Also in an existing demo, so that none can reach an installed MEGAcmd.
	if err := installMega(); err != nil {
		return 0, fmt.Errorf("install the stand-in for MEGAcmd: %w", err)
	}
	if _, err := os.Stat(workbookName); errors.Is(err, fs.ErrNotExist) {
		if err := fill(ctx, *seed, *records); err != nil {
			return 0, err
		}
	} else {
		fmt.Println("Using the existing demo. Pass --reset to create it again.")
	}
	if !*serve {
		return 0, nil
	}

	program := cli.Program{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
	build := os.DirFS(filepath.Join(repository, "web", "dist"))
	if _, err := fs.Stat(build, "index.html"); err == nil {
		program.WebUI = build
	} else {
		fmt.Fprintln(os.Stderr, "web/dist is missing. Run `make web-build` to serve the WebUI.")
	}
	return program.Run(ctx, []string{"serve", "--port", fmt.Sprint(*port)}), nil
}

// enter makes root the working directory, because RecordTree finds its configuration, database, and
// downloads from there. It refuses every folder that could hold something else than a demo.
func enter(repository, root string, reset bool) error {
	root, err := config.AbsolutePath(root)
	if err != nil {
		return err
	}
	settings, err := config.AbsolutePath(filepath.Join(repository, "config"))
	if err != nil {
		return err
	}
	if inside, err := filepath.Rel(settings, root); err == nil && filepath.IsLocal(inside) {
		return fmt.Errorf("%s belongs to the configuration of this repository", root)
	}
	entries, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if len(entries) > 0 {
		if _, err := os.Stat(filepath.Join(root, workbookName)); err != nil {
			return fmt.Errorf("%s is not empty and holds no demo", root)
		}
		if reset {
			if err := os.RemoveAll(root); err != nil {
				return err
			}
		}
	}
	if err := os.MkdirAll(root, 0o777); err != nil {
		return err
	}
	return os.Chdir(root)
}

// installMega puts copies of this program in the place of the MEGAcmd commands and names them in the
// configuration.
func installMega() error {
	if err := os.MkdirAll(megaFolder, 0o777); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(megaFolder, megatest.ScriptFile), []byte(`{"whoami": {"stdout": "Account e-mail: demo@example.invalid\n"}}`), 0o666); err != nil {
		return err
	}
	program, err := os.Executable()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(program)
	if err != nil {
		return err
	}
	command := func(name string) string { return filepath.Join(megaFolder, "mega-"+name+filepath.Ext(program)) }
	first := command("get")
	if err := os.WriteFile(first, data, 0o777); err != nil {
		return err
	}
	for _, name := range []string{"whoami", "login", "logout", "transfers"} {
		if err := os.Remove(command(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := os.Link(first, command(name)); err != nil {
			return err
		}
	}

	path, err := config.Ensure(filepath.FromSlash(config.DefaultPath))
	if err != nil {
		return err
	}
	settings, err := config.Load(path)
	if err != nil {
		return err
	}
	for name, setting := range map[string]*string{
		"get": &settings.MegaGet, "whoami": &settings.MegaWhoami, "login": &settings.MegaLogin, "logout": &settings.MegaLogout,
	} {
		if *setting, err = filepath.Abs(command(name)); err != nil {
			return err
		}
	}
	_, err = config.Save(path, settings)
	return err
}
