package app

import (
	"context"

	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/transfer"
)

// What the callers of App ask for.
type (
	DownloadRequest      = transfer.Request
	ActorDownloadRequest = transfer.ActorRequest
	DownloadHooks        = transfer.Hooks
)

const (
	// DefaultActorCount is the number of records of an actor batch when the user names none.
	DefaultActorCount = transfer.DefaultActorCount
	// DefaultConcurrency is how many WebUI downloads run at once when no number is set.
	DefaultConcurrency = config.DefaultMaxConcurrentDownloads
)

// PlanDownload works out what a download would transfer, where to, and the space it needs.
func (a *App) PlanDownload(ctx context.Context, request DownloadRequest) (*domain.DownloadPlan, error) {
	library, err := a.library(ctx)
	if err != nil {
		return nil, err
	}
	return library.transfers.Plan(ctx, request)
}

// Download carries out a request and records it. See transfer.Service.Download for how it ends.
func (a *App) Download(ctx context.Context, request DownloadRequest, hooks DownloadHooks) (domain.DownloadExecutionResult, error) {
	library, err := a.library(ctx)
	if err != nil {
		return domain.DownloadExecutionResult{}, err
	}
	return library.transfers.Download(ctx, request, hooks)
}

// DownloadActor downloads the undownloaded links of an actor's newest unfinished records.
func (a *App) DownloadActor(ctx context.Context, request ActorDownloadRequest, hooks DownloadHooks) (domain.ActorDownloadResult, error) {
	library, err := a.library(ctx)
	if err != nil {
		return domain.ActorDownloadResult{}, err
	}
	return library.transfers.DownloadActor(ctx, request, hooks)
}

// ResumeRequest returns the request that finishes a recorded download.
func (a *App) ResumeRequest(ctx context.Context, downloadID int64) (DownloadRequest, error) {
	library, err := a.library(ctx)
	if err != nil {
		return DownloadRequest{}, err
	}
	return library.transfers.ResumeRequest(ctx, downloadID)
}

// DownloadLog returns everything that MEGAcmd wrote during a download.
func (a *App) DownloadLog(ctx context.Context, downloadID int64) (string, error) {
	library, err := a.library(ctx)
	if err != nil {
		return "", err
	}
	return library.transfers.Log(ctx, downloadID)
}

// DownloadConcurrency returns how many WebUI downloads may run at once. When the configuration is
// unusable, it returns the default together with the error.
func (a *App) DownloadConcurrency() (int64, error) {
	_, settings, err := a.ensureSettings()
	if err != nil {
		return config.Default().MaxConcurrentDownloads, err
	}
	return settings.MaxConcurrentDownloads, nil
}

// MegaStatus returns the MEGA login state and where each MEGAcmd command was found.
func (a *App) MegaStatus(ctx context.Context) (domain.MegaAccountStatus, error) {
	return a.accounts.AccountStatus(ctx)
}

// MegaLogin logs in to MEGA. authCode may be empty. The password is passed on to MEGAcmd and not
// stored.
func (a *App) MegaLogin(ctx context.Context, email, password, authCode string) (domain.MegaAccountStatus, error) {
	return a.accounts.Login(ctx, email, password, authCode)
}

// MegaLogout logs out of MEGA.
func (a *App) MegaLogout(ctx context.Context) (domain.MegaAccountStatus, error) {
	return a.accounts.Logout(ctx)
}
