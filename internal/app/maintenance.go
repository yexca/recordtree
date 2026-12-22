package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/mega"
	"github.com/yexca/recordtree/internal/store"
)

// The statuses of a check.
const (
	pass = "pass"
	warn = "warn"
	fail = "fail"
)

// Doctor checks the configuration, the database, the folders, and MEGAcmd. A problem is a failed
// check, not an error.
func (a *App) Doctor(ctx context.Context) (domain.DoctorResult, error) {
	settings, err := config.Load(a.configPath)
	if configError, ok := errors.AsType[*domain.ConfigError](err); ok {
		return domain.DoctorResult{Checks: []domain.DoctorCheck{{Name: "config", Status: fail, Message: configError.Message}}}, nil
	}
	if err != nil {
		return domain.DoctorResult{}, err
	}
	checks, err := a.localChecks(ctx, settings)
	if err != nil {
		return domain.DoctorResult{}, err
	}
	whoami, whoamiErr := mega.FindExecutable(settings.MegaWhoami)
	get, getErr := mega.FindExecutable(settings.MegaGet)
	login := domain.DoctorCheck{Name: "mega_login", Status: warn, Message: "Skipped because mega-whoami is unavailable."}
	if whoamiErr == nil {
		status, err := mega.CheckLogin(ctx, whoami)
		if err != nil {
			return domain.DoctorResult{}, err
		}
		login = domain.DoctorCheck{Name: "mega_login", Status: pass, Message: status.Message}
		if !status.LoggedIn {
			login.Status, login.Message = fail, "MEGA is not logged in. Use Settings or run mega-login."
		}
	}
	return domain.DoctorResult{Checks: append(checks, check("mega-whoami", whoami, whoamiErr), check("mega-get", get, getErr), login)}, nil
}

// check passes with a message, or fails with an error.
func check(name, message string, err error) domain.DoctorCheck {
	if err != nil {
		return domain.DoctorCheck{Name: name, Status: fail, Message: err.Error()}
	}
	return domain.DoctorCheck{Name: name, Status: pass, Message: message}
}

// localChecks returns the checks that need no other program. The configuration was loaded, so it
// passes.
func (a *App) localChecks(ctx context.Context, settings config.Config) ([]domain.DoctorCheck, error) {
	configPath, err := config.AbsolutePath(a.configPath)
	if err != nil {
		return nil, err
	}
	checks := []domain.DoctorCheck{check("config", configPath, nil)}

	version, err := storedSchemaVersion(ctx, settings.DatabasePath)
	checks = append(checks, check("database", settings.DatabasePath, err))
	switch {
	case err != nil:
		checks = append(checks, check("schema", "", errors.New("Schema version could not be read.")))
	case version == "":
		checks = append(checks, check("schema", "", errors.New("schema_version is missing.")))
	default:
		checks = append(checks, check("schema", version, nil))
	}

	return append(checks,
		check("downloads_dir", settings.DownloadsDir, testFolder(settings.DownloadsDir)),
		check("logs_dir", settings.LogsDir, testFolder(settings.LogsDir)),
		check("cache_dir", settings.CacheDir, testFolder(settings.CacheDir)),
	), nil
}

// storedSchemaVersion reads the version of a database, also of one that this release cannot use.
func storedSchemaVersion(ctx context.Context, path string) (version string, err error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return "", databaseMissing(path)
	}
	db, err := store.Open(ctx, path)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	return db.StoredSchemaVersion(ctx)
}

// testFolder creates a folder when it is missing and writes a file to it.
func testFolder(path string) error {
	if err := os.MkdirAll(path, 0o777); err != nil {
		return err
	}
	probe := filepath.Join(path, ".recordtree_write_test")
	if err := os.WriteFile(probe, []byte("ok"), 0o666); err != nil {
		return err
	}
	return os.Remove(probe)
}

// MaintenanceSummary returns the local checks, the backups, and the state of the library.
func (a *App) MaintenanceSummary(ctx context.Context) (domain.MaintenanceSummary, error) {
	_, settings, err := a.ensureSettings()
	if err != nil {
		return domain.MaintenanceSummary{}, err
	}
	summary := domain.MaintenanceSummary{DatabasePath: settings.DatabasePath, BackupDir: backupFolder(settings)}
	if summary.Stats, err = a.Stats(ctx); err != nil {
		return domain.MaintenanceSummary{}, err
	}
	if file, err := os.Stat(settings.DatabasePath); err == nil {
		summary.DatabaseSizeBytes = new(file.Size())
	}
	if summary.Checks, err = a.localChecks(ctx, settings); err != nil {
		return domain.MaintenanceSummary{}, err
	}
	summary.OK = domain.DoctorResult{Checks: summary.Checks}.OK()
	if summary.Backups, err = listBackups(summary.BackupDir); err != nil {
		return domain.MaintenanceSummary{}, err
	}
	if len(summary.Backups) > 0 {
		summary.LatestBackup = &summary.Backups[0]
	}
	return summary, nil
}

// A backup is named by the time of its creation.
const (
	backupPrefix = "recordtree-"
	backupSuffix = ".sqlite3"
	backupTime   = "20060102T150405Z"
)

func backupFolder(settings config.Config) string { return filepath.Join(settings.LogsDir, "backups") }

// Backup copies the database to a new file in the backup folder.
func (a *App) Backup(ctx context.Context) (domain.BackupSummary, error) {
	_, settings, err := a.ensureSettings()
	if err != nil {
		return domain.BackupSummary{}, err
	}
	library, err := a.open(ctx, settings.DatabasePath, false)
	if err != nil {
		return domain.BackupSummary{}, err
	}
	folder := backupFolder(settings)
	if err := createFolders(folder); err != nil {
		return domain.BackupSummary{}, err
	}
	createdAt := time.Now().UTC().Format(backupTime)
	path := filepath.Join(folder, backupPrefix+createdAt+backupSuffix)
	if err := library.db.Backup(ctx, path); err != nil {
		return domain.BackupSummary{}, err
	}
	file, err := os.Stat(path)
	if err != nil {
		return domain.BackupSummary{}, fmt.Errorf("check backup: %w", err)
	}
	return domain.BackupSummary{Path: path, SizeBytes: file.Size(), CreatedAt: createdAt}, nil
}

// ListBackups returns the backups from new to old.
func (a *App) ListBackups() ([]domain.BackupSummary, error) {
	_, settings, err := a.ensureSettings()
	if err != nil {
		return nil, err
	}
	return listBackups(backupFolder(settings))
}

func listBackups(folder string) ([]domain.BackupSummary, error) {
	entries, err := os.ReadDir(folder)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("list backups: %w", err)
	}
	var files []fs.FileInfo
	for _, entry := range entries {
		if !isBackupName(entry.Name()) {
			continue
		}
		if file, err := entry.Info(); err == nil { // Otherwise it was deleted meanwhile.
			files = append(files, file)
		}
	}
	slices.SortStableFunc(files, func(a, b fs.FileInfo) int { return b.ModTime().Compare(a.ModTime()) })
	backups := make([]domain.BackupSummary, len(files))
	for i, file := range files {
		backups[i] = domain.BackupSummary{
			Path: filepath.Join(folder, file.Name()), SizeBytes: file.Size(), CreatedAt: utcSeconds(file.ModTime()),
		}
	}
	return backups, nil
}

func isBackupName(name string) bool {
	return strings.HasPrefix(name, backupPrefix) && strings.HasSuffix(name, backupSuffix)
}

// BackupPath returns the path of the backup with a file name.
func (a *App) BackupPath(fileName string) (string, error) {
	if !isBackupName(fileName) {
		return "", &domain.ValidationError{Message: "Backup filename is not valid."}
	}
	if filepath.Base(fileName) != fileName || !filepath.IsLocal(fileName) {
		return "", &domain.ValidationError{Message: "Backup filename must not include a path."}
	}
	_, settings, err := a.ensureSettings()
	if err != nil {
		return "", err
	}
	folder, err := config.AbsolutePath(backupFolder(settings))
	if err != nil {
		return "", err
	}
	path, err := config.AbsolutePath(filepath.Join(folder, fileName))
	if err != nil {
		return "", err
	}
	if filepath.Dir(path) != folder { // A symbolic link.
		return "", &domain.ValidationError{Message: "Backup filename is outside the backup directory."}
	}
	if file, err := os.Stat(path); err != nil || !file.Mode().IsRegular() {
		return "", &domain.NotFoundError{Message: "Backup not found: " + fileName}
	}
	return path, nil
}

// CheckIntegrity checks the structure of the database and its references.
func (a *App) CheckIntegrity(ctx context.Context) (domain.IntegrityResult, error) {
	return query(ctx, a, func(l store.Reader) (domain.IntegrityResult, error) {
		structure, err := l.QuickCheck(ctx)
		if err != nil {
			return domain.IntegrityResult{}, err
		}
		violations, err := l.CountForeignKeyViolations(ctx)
		if err != nil {
			return domain.IntegrityResult{}, err
		}
		checks := []domain.DoctorCheck{
			{Name: "quick_check", Status: pass, Message: structure},
			{Name: "foreign_key_check", Status: pass, Message: fmt.Sprintf("%d violation(s)", violations)},
		}
		if structure != "ok" {
			checks[0].Status = fail
		}
		if violations > 0 {
			checks[1].Status = fail
		}
		return domain.IntegrityResult{
			OK: structure == "ok" && violations == 0, QuickCheck: structure, ForeignKeyViolations: violations, Checks: checks,
		}, nil
	})
}

// CountOrphans counts the rows that nothing refers to and those that refer to a missing row.
func (a *App) CountOrphans(ctx context.Context) (domain.OrphanReport, error) {
	return query(ctx, a, func(l store.Reader) (domain.OrphanReport, error) { return l.CountOrphans(ctx) })
}

// Analyze refreshes the statistics that SQLite plans queries with.
func (a *App) Analyze(ctx context.Context) (domain.MaintenanceActionResult, error) {
	return a.maintain(ctx, "SQLite query planner statistics refreshed.", (*store.DB).Analyze)
}

// Vacuum rebuilds the database file without its unused space.
func (a *App) Vacuum(ctx context.Context) (domain.MaintenanceActionResult, error) {
	return a.maintain(ctx, "SQLite database vacuum completed.", (*store.DB).Vacuum)
}

func (a *App) maintain(ctx context.Context, message string, action func(*store.DB, context.Context) error) (domain.MaintenanceActionResult, error) {
	startedAt := utcSeconds(time.Now())
	library, err := a.library(ctx)
	if err != nil {
		return domain.MaintenanceActionResult{}, err
	}
	if err := action(library.db, ctx); err != nil {
		return domain.MaintenanceActionResult{}, err
	}
	return domain.MaintenanceActionResult{OK: true, Message: message, StartedAt: startedAt, FinishedAt: utcSeconds(time.Now())}, nil
}

func utcSeconds(moment time.Time) string { return moment.UTC().Format("2006-01-02T15:04:05Z") }
