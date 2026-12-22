package transfer

import (
	"os"
	"path/filepath"

	"github.com/yexca/recordtree/internal/domain"
)

// Disk tells how much space is left.
type Disk interface {
	// FreeBytes returns the bytes that this user can still write to the disk of an existing folder.
	FreeBytes(folder string) (int64, error)
}

// SystemDisk asks the operating system.
type SystemDisk struct{}

// nearestFolder returns path, or the closest folder above it that exists.
func nearestFolder(path string) (string, error) {
	for folder := path; ; folder = filepath.Dir(folder) {
		if info, err := os.Stat(folder); err == nil && info.IsDir() {
			return folder, nil
		}
		if filepath.Dir(folder) == folder {
			return "", &domain.ValidationError{Message: "No existing parent directory for output path: " + path}
		}
	}
}
