package app

import (
	"encoding/json/jsontext"

	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
)

// Settings is what the settings page shows. Its JSON is the one of the API.
type Settings struct {
	Paths     SettingsPaths     `json:"paths"`
	Download  DownloadSettings  `json:"download"`
	Variables templateVariables `json:"variables"`
}

// SettingsPaths holds the folders that the settings page shows but does not change.
type SettingsPaths struct {
	Downloads string `json:"downloads"`
}

// DownloadSettings holds the settings that the settings page changes.
type DownloadSettings struct {
	MaxConcurrentDownloads int64  `json:"max_concurrent_downloads"`
	FolderTemplate         string `json:"folder_template"`
	SafetyMarginPercent    int64  `json:"safety_margin_percent"`
	MinimumFreeSpaceMB     int64  `json:"minimum_free_space_mb"`
	IncludePar2ByDefault   bool   `json:"include_par2_by_default"`
}

// templateVariables describes the variables of the folder template.
type templateVariables []domain.TemplateVariable

// MarshalJSONTo writes an object from name to description that keeps the order of the list.
func (v templateVariables) MarshalJSONTo(encoder *jsontext.Encoder) error {
	tokens := []jsontext.Token{jsontext.BeginObject}
	for _, variable := range v {
		tokens = append(tokens, jsontext.String(variable.Name), jsontext.String(variable.Description))
	}
	for _, token := range append(tokens, jsontext.EndObject) {
		if err := encoder.WriteToken(token); err != nil {
			return err
		}
	}
	return nil
}

// Settings returns the current settings.
func (a *App) Settings() (Settings, error) {
	_, settings, err := a.ensureSettings()
	if err != nil {
		return Settings{}, err
	}
	return Settings{
		Paths: SettingsPaths{Downloads: config.DisplayPath(settings.DownloadsDir)},
		Download: DownloadSettings{
			MaxConcurrentDownloads: settings.MaxConcurrentDownloads,
			FolderTemplate:         settings.FolderTemplate,
			SafetyMarginPercent:    settings.SafetyMarginPercent,
			MinimumFreeSpaceMB:     settings.SafetyMarginMinMB,
			IncludePar2ByDefault:   settings.IncludePar2ByDefault,
		},
		Variables: domain.DownloadTemplateVariables(),
	}, nil
}

// UpdateDownloadSettings checks and saves the download settings and returns all settings.
func (a *App) UpdateDownloadSettings(changed DownloadSettings) (Settings, error) {
	a.settings.Lock()
	defer a.settings.Unlock()
	path, settings, err := a.ensureSettings()
	if err != nil {
		return Settings{}, err
	}
	if changed.SafetyMarginPercent < 0 {
		return Settings{}, &domain.ValidationError{Message: "Safety margin percent must be non-negative."}
	}
	if changed.MinimumFreeSpaceMB < 0 {
		return Settings{}, &domain.ValidationError{Message: "Minimum free space must be non-negative."}
	}
	template, err := domain.NormalizeDownloadFolderTemplate(changed.FolderTemplate)
	if err != nil {
		return Settings{}, err
	}
	if err := config.ValidateMaxConcurrentDownloads(changed.MaxConcurrentDownloads); err != nil {
		return Settings{}, err
	}
	settings.MaxConcurrentDownloads = changed.MaxConcurrentDownloads
	settings.SafetyMarginPercent = changed.SafetyMarginPercent
	settings.SafetyMarginMinMB = changed.MinimumFreeSpaceMB
	settings.IncludePar2ByDefault = changed.IncludePar2ByDefault
	settings.FolderTemplate = template
	if _, err := config.Save(path, settings); err != nil {
		return Settings{}, err
	}
	return a.Settings()
}
