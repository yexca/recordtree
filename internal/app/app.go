// Package app is the application service layer. It coordinates the configuration, the library
// database, imports, and downloads, and it is the only package that the CLI and the WebUI API call
// for that.
package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/importer"
	"github.com/yexca/recordtree/internal/store"
	"github.com/yexca/recordtree/internal/transfer"
)

// App is safe for concurrent use. It finds everything from the configuration file, whose relative
// paths start at the working directory.
type App struct {
	configPath string
	disk       transfer.Disk
	accounts   *transfer.Service // Has no library, so the MEGA account works without one.

	settings sync.Mutex // Held while the configuration file changes.

	mutex   sync.Mutex // Guards the fields below.
	current *library   // Nil until it is needed.
	retired []*library // Replaced by current, but work may still use them.
}

// New returns an App for the working directory. It touches no file yet.
func New() *App {
	return newApp(transfer.SystemDisk{})
}

func newApp(disk transfer.Disk) *App {
	path := filepath.FromSlash(config.DefaultPath)
	return &App{configPath: path, disk: disk, accounts: transfer.New(nil, path, disk)}
}

// Close closes the library. Everything that uses the App must have ended.
func (a *App) Close() error {
	a.mutex.Lock()
	defer a.mutex.Unlock()
	var err error
	for _, opened := range append(a.retired, a.current) {
		if opened != nil {
			err = errors.Join(err, opened.db.Close())
		}
	}
	a.current, a.retired = nil, nil
	return err
}

// library is an open database with the services that work on it.
type library struct {
	db        *store.DB
	transfers *transfer.Service
	file      os.FileInfo // Identifies the database file.
	recovered atomic.Bool // Whether downloads of an earlier process were marked as interrupted.
}

// open returns the library in the database file at path. It opens the file once and again only
// after the configuration names another file or something replaced the file, such as a restored
// backup. A missing file is a ConfigError unless create is set.
func (a *App) open(ctx context.Context, path string, create bool) (*library, error) {
	a.mutex.Lock()
	defer a.mutex.Unlock()
	file, err := os.Stat(path)
	missing := errors.Is(err, fs.ErrNotExist)
	switch {
	case missing && !create:
		return nil, databaseMissing(path)
	case err != nil && !missing:
		return nil, fmt.Errorf("check database: %w", err)
	case !missing && a.current != nil && a.current.db.Path() == path && os.SameFile(file, a.current.file):
		return a.current, nil
	}

	db, err := store.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	if err := db.RequireSupportedSchema(ctx); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	if file, err = os.Stat(path); err != nil {
		return nil, errors.Join(fmt.Errorf("check database: %w", err), db.Close())
	}
	if a.current != nil {
		a.retired = append(a.retired, a.current)
	}
	a.current = &library{db: db, transfers: transfer.New(db, a.configPath, a.disk), file: file}
	return a.current, nil
}

func databaseMissing(path string) error {
	return &domain.ConfigError{Message: "Database file does not exist: " + path}
}

// library returns the existing library that the configuration names.
func (a *App) library(ctx context.Context) (*library, error) {
	settings, err := config.Load(a.configPath)
	if err != nil {
		return nil, err
	}
	return a.open(ctx, settings.DatabasePath, false)
}

// ensureSettings loads the configuration file, which it creates when it is missing. path is
// absolute.
func (a *App) ensureSettings() (path string, settings config.Config, err error) {
	if path, err = config.Ensure(a.configPath); err != nil {
		return "", config.Config{}, err
	}
	settings, err = config.Load(path)
	return path, settings, err
}

// Init creates the configuration, the folders, and the database where they are missing, and
// upgrades an existing database. The first call also marks the downloads that an earlier process
// left unfinished as interrupted.
func (a *App) Init(ctx context.Context) (domain.InitResult, error) {
	path, settings, err := a.ensureSettings()
	if err != nil {
		return domain.InitResult{}, err
	}
	if err := createFolders(settings.DownloadsDir, settings.LogsDir, settings.CacheDir); err != nil {
		return domain.InitResult{}, err
	}
	library, err := a.prepare(ctx, settings)
	if err != nil {
		return domain.InitResult{}, err
	}
	if library.recovered.CompareAndSwap(false, true) {
		if _, err := library.transfers.MarkInterrupted(ctx); err != nil {
			library.recovered.Store(false)
			return domain.InitResult{}, err
		}
	}
	version, err := library.db.StoredSchemaVersion(ctx)
	if err != nil {
		return domain.InitResult{}, err
	}
	return domain.InitResult{
		ConfigPath: path, DatabasePath: settings.DatabasePath, DownloadsDir: settings.DownloadsDir,
		LogsDir: settings.LogsDir, CacheDir: settings.CacheDir, SchemaVersion: version,
	}, nil
}

// prepare opens the library with its current schema and creates it when it is missing.
func (a *App) prepare(ctx context.Context, settings config.Config) (*library, error) {
	if err := createFolders(filepath.Dir(settings.DatabasePath)); err != nil {
		return nil, err
	}
	library, err := a.open(ctx, settings.DatabasePath, true)
	if err != nil {
		return nil, err
	}
	return library, library.db.InitializeSchema(ctx)
}

func createFolders(paths ...string) error {
	for _, path := range paths {
		if err := os.MkdirAll(path, 0o777); err != nil {
			return fmt.Errorf("create folder: %w", err)
		}
	}
	return nil
}

// ImportOptions tell what an import may do and who hears about its progress.
type ImportOptions = importer.Options

// Import makes the library match the workbook at path and creates the library when it is missing.
// Without the option for it, a workbook that leaves out many records is a LargeRemovalError. The
// function for the progress must be quick and must not call the App.
func (a *App) Import(ctx context.Context, path string, options ImportOptions) (domain.ImportResult, error) {
	// A mistyped path leaves no new library behind.
	if err := importer.CheckSource(path); err != nil {
		return domain.ImportResult{}, err
	}
	_, settings, err := a.ensureSettings()
	if err != nil {
		return domain.ImportResult{}, err
	}
	library, err := a.prepare(ctx, settings)
	if err != nil {
		return domain.ImportResult{}, err
	}
	result, err := importer.Import(ctx, library.db, settings, path, options)
	if err != nil {
		return domain.ImportResult{}, err
	}
	return *result, nil
}
