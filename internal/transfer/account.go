package transfer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/mega"
)

// AccountStatus returns the login state and where each MEGAcmd command was found. A missing
// configuration file is created.
func (s *Service) AccountStatus(ctx context.Context) (domain.MegaAccountStatus, error) {
	settings, err := s.ensureSettings()
	if err != nil {
		return domain.MegaAccountStatus{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return domain.MegaAccountStatus{}, fmt.Errorf("find home folder: %w", err)
	}
	status := domain.MegaAccountStatus{
		Login:          domain.MegaLoginStatus{ExitCode: 1, Message: "Skipped because mega-whoami is unavailable."},
		MegaGet:        commandStatus(settings.MegaGet),
		MegaWhoami:     commandStatus(settings.MegaWhoami),
		MegaLogin:      commandStatus(settings.MegaLogin),
		MegaLogout:     commandStatus(settings.MegaLogout),
		HomeDir:        home,
		PersistenceDir: persistenceFolder(home),
	}
	if status.MegaWhoami.Resolved != nil {
		if status.Login, err = mega.CheckLogin(ctx, *status.MegaWhoami.Resolved); err != nil {
			return domain.MegaAccountStatus{}, err
		}
	}
	return status, nil
}

// Login logs in to MEGA and returns the new status. authCode may be empty. A refused login is an
// ExternalToolError without the password.
func (s *Service) Login(ctx context.Context, email, password, authCode string) (domain.MegaAccountStatus, error) {
	if email = domain.Strip(email); email == "" {
		return domain.MegaAccountStatus{}, &domain.ValidationError{Message: "MEGA email is required."}
	}
	if password == "" {
		return domain.MegaAccountStatus{}, &domain.ValidationError{Message: "MEGA password is required."}
	}
	settings, err := s.ensureSettings()
	if err != nil {
		return domain.MegaAccountStatus{}, err
	}
	result, err := mega.Login(ctx, settings.MegaLogin, email, password, domain.Strip(authCode))
	return s.changedStatus(ctx, "mega-login", result, err)
}

// Logout logs out of MEGA and returns the new status.
func (s *Service) Logout(ctx context.Context) (domain.MegaAccountStatus, error) {
	settings, err := s.ensureSettings()
	if err != nil {
		return domain.MegaAccountStatus{}, err
	}
	result, err := mega.Logout(ctx, settings.MegaLogout)
	return s.changedStatus(ctx, "mega-logout", result, err)
}

// changedStatus returns the status after a command, or an ExternalToolError when it failed.
func (s *Service) changedStatus(ctx context.Context, command string, result domain.MegaCommandResult, err error) (domain.MegaAccountStatus, error) {
	if err != nil {
		return domain.MegaAccountStatus{}, err
	}
	if result.ExitCode != 0 {
		message := mega.CombineOutput(result)
		if message == "" {
			message = fmt.Sprintf("%s failed with exit code %d.", command, result.ExitCode)
		}
		return domain.MegaAccountStatus{}, &domain.ExternalToolError{Message: message}
	}
	return s.AccountStatus(ctx)
}

func (s *Service) ensureSettings() (config.Config, error) {
	path, err := config.Ensure(s.configPath)
	if err != nil {
		return config.Config{}, err
	}
	return config.Load(path)
}

func commandStatus(configured string) domain.MegaCommandStatus {
	path, err := mega.FindExecutable(configured)
	if err != nil {
		return domain.MegaCommandStatus{Configured: configured, Message: err.Error()}
	}
	return domain.MegaCommandStatus{Configured: configured, Resolved: &path, Available: true, Message: path}
}

// persistenceFolder returns the folder to keep so that the MEGAcmd login survives. In a container
// that runs as root this is the whole home folder.
func persistenceFolder(home string) string {
	if runtime.GOOS != "windows" && home == "/root" {
		return home
	}
	return filepath.Join(home, ".megaCmd")
}
