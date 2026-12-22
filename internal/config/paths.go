package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ResolvePath returns a configured path as an absolute path. A relative path is relative to
// baseDir, and its symbolic links are resolved. A leading "~" is the home directory.
func ResolvePath(baseDir, path string) (string, error) {
	path, err := expandUser(path)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	if filepath.VolumeName(path) != "" || path != "" && os.IsPathSeparator(path[0]) {
		// Windows only: relative to the current directory of a drive, or to its root.
		return absolute(path)
	}
	return absolute(filepath.Join(baseDir, path))
}

// DisplayPath returns path relative to the working directory, with forward slashes, or unchanged
// when it is not below it. Saved configuration and settings show paths in this form.
func DisplayPath(path string) string {
	resolved, err := absolute(path)
	if err != nil {
		return path
	}
	workingDir, err := absolute(".")
	if err != nil {
		return path
	}
	relative, err := filepath.Rel(workingDir, resolved)
	if err != nil || !filepath.IsLocal(relative) {
		return path
	}
	return filepath.ToSlash(relative)
}

// AbsolutePath returns path as an absolute path with the symbolic links of its existing part
// resolved. A leading "~" is the home directory.
func AbsolutePath(path string) (string, error) {
	path, err := expandUser(path)
	if err != nil {
		return "", err
	}
	return absolute(path)
}

// absolute returns the absolute path with the symbolic links of its existing part resolved.
func absolute(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}
	missing := ""
	for existing := path; ; existing = filepath.Dir(existing) {
		resolved, err := filepath.EvalSymlinks(existing)
		if err == nil {
			return filepath.Join(resolved, missing), nil
		}
		if !errors.Is(err, fs.ErrNotExist) || filepath.Dir(existing) == existing {
			return path, nil
		}
		missing = filepath.Join(filepath.Base(existing), missing)
	}
}

func expandUser(path string) (string, error) {
	rest, ok := strings.CutPrefix(path, "~")
	if !ok || rest != "" && !os.IsPathSeparator(rest[0]) {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("expand %s: %w", path, err)
	}
	return filepath.Join(home, rest), nil
}

// prepare expands path and creates the directory that will hold the file.
func prepare(path string) (string, error) {
	path, err := expandUser(path)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return "", fmt.Errorf("create config directory: %w", err)
	}
	return path, nil
}
