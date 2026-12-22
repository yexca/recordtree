// Package config loads and saves config/config.toml.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/yexca/recordtree/internal/domain"
)

const (
	// DefaultPath is the configuration file, relative to the working directory.
	DefaultPath = "config/config.toml"
	// MaxConcurrentDownloads is the highest value of Config.MaxConcurrentDownloads.
	MaxConcurrentDownloads = 8
	// DefaultMaxConcurrentDownloads applies when the file sets no number.
	DefaultMaxConcurrentDownloads = 2
)

// Config is the content of the configuration file. Its paths are absolute; the file holds paths
// below the working directory relative to it.
type Config struct {
	DatabasePath           string
	DownloadsDir           string
	LogsDir                string
	CacheDir               string
	MaxConcurrentDownloads int64
	SafetyMarginPercent    int64
	SafetyMarginMinMB      int64
	IncludePar2ByDefault   bool
	FolderTemplate         string
	MegaGet                string
	MegaWhoami             string
	MegaLogin              string
	MegaLogout             string
}

// Default returns the values that apply where the file sets none. Its paths are relative.
func Default() Config {
	return Config{
		DatabasePath:           "config/recordtree.sqlite3",
		DownloadsDir:           "downloads",
		LogsDir:                "config/logs",
		CacheDir:               "cache",
		MaxConcurrentDownloads: DefaultMaxConcurrentDownloads,
		SafetyMarginPercent:    5,
		SafetyMarginMinMB:      10240,
		IncludePar2ByDefault:   false,
		FolderTemplate:         domain.DefaultDownloadFolderTemplate,
		MegaGet:                "mega-get",
		MegaWhoami:             "mega-whoami",
		MegaLogin:              "mega-login",
		MegaLogout:             "mega-logout",
	}
}

// Ensure writes the default configuration to path unless the file exists, and returns the absolute
// path of the file.
func Ensure(path string) (string, error) {
	path, err := prepare(path)
	if err != nil {
		return "", err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if errors.Is(err, fs.ErrExist) {
		return absolute(path)
	}
	if err != nil {
		return "", fmt.Errorf("create config: %w", err)
	}
	_, err = file.WriteString(format(Default()))
	if err := errors.Join(err, file.Close()); err != nil {
		return "", fmt.Errorf("write config: %w", err)
	}
	return absolute(path)
}

// Load reads the configuration file. Missing sections and values take their defaults. A missing
// file, invalid TOML, or a value of the wrong type or range is a ConfigError; an unusable folder
// template is a ValidationError.
func Load(path string) (Config, error) {
	path, err := expandUser(path)
	if err != nil {
		return Config{}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, &domain.ConfigError{Message: "Config file does not exist: " + path}
	}
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	var root map[string]any
	if err := toml.Unmarshal(data, &root); err != nil {
		return Config{}, &domain.ConfigError{Message: "Config file is invalid TOML: " + path, Err: err}
	}

	workingDir, err := os.Getwd()
	if err != nil {
		return Config{}, fmt.Errorf("resolve config paths: %w", err)
	}
	config := Default()
	reader := reader{workingDir: workingDir}
	paths := reader.section(root, "paths")
	download := reader.section(root, "download")
	mega := reader.section(root, "mega")
	reader.path(paths, "database", &config.DatabasePath)
	reader.path(paths, "downloads", &config.DownloadsDir)
	reader.path(paths, "logs", &config.LogsDir)
	reader.path(paths, "cache", &config.CacheDir)
	reader.concurrency(download, "max_concurrent_downloads", &config.MaxConcurrentDownloads)
	reader.nonNegative(download, "safety_margin_percent", &config.SafetyMarginPercent)
	reader.nonNegative(download, "safety_margin_min_mb", &config.SafetyMarginMinMB)
	reader.boolean(download, "include_par2_by_default", &config.IncludePar2ByDefault)
	reader.template(download, "folder_template", &config.FolderTemplate)
	reader.text(mega, "mega_get", &config.MegaGet)
	reader.text(mega, "mega_whoami", &config.MegaWhoami)
	reader.text(mega, "mega_login", &config.MegaLogin)
	reader.text(mega, "mega_logout", &config.MegaLogout)
	if reader.err != nil {
		return Config{}, reader.err
	}
	return config, nil
}

// Save writes config to path and returns the absolute path of the file.
func Save(path string, config Config) (string, error) {
	path, err := prepare(path)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(format(config)), 0o666); err != nil {
		return "", fmt.Errorf("write config: %w", err)
	}
	return absolute(path)
}

// ValidateMaxConcurrentDownloads returns a ConfigError unless value is from 1 to
// MaxConcurrentDownloads.
func ValidateMaxConcurrentDownloads(value int64) error {
	if value < 1 || value > MaxConcurrentDownloads {
		return concurrencyError()
	}
	return nil
}

func concurrencyError() error {
	return &domain.ConfigError{
		Message: fmt.Sprintf("Config value max_concurrent_downloads must be an integer from 1 to %d.", MaxConcurrentDownloads),
	}
}

// reader copies values out of the decoded file and keeps the first error.
type reader struct {
	workingDir string
	err        error
}

func (r *reader) fail(format string, args ...any) {
	if r.err == nil {
		r.err = &domain.ConfigError{Message: fmt.Sprintf(format, args...)}
	}
}

func (r *reader) section(root map[string]any, name string) map[string]any {
	value, ok := root[name]
	if !ok {
		return nil
	}
	section, ok := value.(map[string]any)
	if !ok {
		r.fail("Config section [%s] must be a table.", name)
	}
	return section
}

func (r *reader) text(section map[string]any, key string, target *string) {
	value, ok := section[key]
	if !ok {
		return
	}
	text, ok := value.(string)
	if !ok || domain.Strip(text) == "" {
		r.fail("Config value %s must be a non-empty string.", key)
		return
	}
	*target = text
}

func (r *reader) path(section map[string]any, key string, target *string) {
	r.text(section, key, target)
	resolved, err := ResolvePath(r.workingDir, *target)
	if err != nil && r.err == nil {
		r.err = err
	}
	*target = resolved
}

func (r *reader) template(section map[string]any, key string, target *string) {
	r.text(section, key, target)
	normalized, err := domain.NormalizeDownloadFolderTemplate(*target)
	if err != nil && r.err == nil {
		r.err = err
	}
	*target = normalized
}

func (r *reader) nonNegative(section map[string]any, key string, target *int64) {
	value, ok := section[key]
	if !ok {
		return
	}
	number, ok := value.(int64)
	if !ok || number < 0 {
		r.fail("Config value %s must be a non-negative integer.", key)
		return
	}
	*target = number
}

func (r *reader) concurrency(section map[string]any, key string, target *int64) {
	value, ok := section[key]
	if !ok {
		return
	}
	number, ok := value.(int64)
	if !ok || ValidateMaxConcurrentDownloads(number) != nil {
		if r.err == nil {
			r.err = concurrencyError()
		}
		return
	}
	*target = number
}

func (r *reader) boolean(section map[string]any, key string, target *bool) {
	value, ok := section[key]
	if !ok {
		return
	}
	flag, ok := value.(bool)
	if !ok {
		r.fail("Config value %s must be true or false.", key)
		return
	}
	*target = flag
}

// format writes the configuration file. The layout is fixed, so saving settings changes only the
// lines of changed values.
func format(config Config) string {
	return `[paths]
database = ` + quote(DisplayPath(config.DatabasePath)) + `
downloads = ` + quote(DisplayPath(config.DownloadsDir)) + `
logs = ` + quote(DisplayPath(config.LogsDir)) + `
cache = ` + quote(DisplayPath(config.CacheDir)) + `

[download]
max_concurrent_downloads = ` + strconv.FormatInt(config.MaxConcurrentDownloads, 10) + `
safety_margin_percent = ` + strconv.FormatInt(config.SafetyMarginPercent, 10) + `
safety_margin_min_mb = ` + strconv.FormatInt(config.SafetyMarginMinMB, 10) + `
include_par2_by_default = ` + strconv.FormatBool(config.IncludePar2ByDefault) + `
folder_template = ` + quote(config.FolderTemplate) + `

[mega]
mega_get = ` + quote(config.MegaGet) + `
mega_whoami = ` + quote(config.MegaWhoami) + `
mega_login = ` + quote(config.MegaLogin) + `
mega_logout = ` + quote(config.MegaLogout) + `
`
}

// quote writes a TOML basic string.
func quote(value string) string {
	var quoted strings.Builder
	quoted.WriteByte('"')
	for _, r := range value {
		switch {
		case r == '\\' || r == '"':
			quoted.WriteByte('\\')
			quoted.WriteRune(r)
		case r < 0x20 && r != '\t' || r == 0x7f:
			fmt.Fprintf(&quoted, `\u%04X`, r)
		default:
			quoted.WriteRune(r)
		}
	}
	quoted.WriteByte('"')
	return quoted.String()
}
