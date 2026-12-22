package app

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/importer"
)

var unsafeUploadChars = regexp.MustCompile(`[^A-Za-z0-9._ -]+`)

// SaveUpload stores a workbook to import in the cache folder, where it stays after the import, and
// returns its path. fileName is the name that the browser sent. A name without a workbook
// extension is a ValidationError, for which content is not read.
func (a *App) SaveUpload(fileName string, content io.Reader) (path string, err error) {
	name, err := cleanUploadName(fileName)
	if err != nil {
		return "", err
	}
	_, settings, err := a.ensureSettings()
	if err != nil {
		return "", err
	}
	folder := filepath.Join(settings.CacheDir, "uploads")
	if err := createFolders(folder); err != nil {
		return "", err
	}
	var token [6]byte
	rand.Read(token[:])
	path = filepath.Join(folder, hex.EncodeToString(token[:])+"_"+name)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return "", fmt.Errorf("save upload: %w", err)
	}
	source := &uploadReader{Reader: content}
	_, err = io.Copy(file, source)
	if err = errors.Join(err, file.Close()); err != nil {
		os.Remove(path)
		if source.err != nil {
			return "", &domain.ValidationError{Message: "The uploaded file did not arrive completely.", Err: err}
		}
		return "", fmt.Errorf("save upload: %w", err)
	}
	return path, nil
}

// uploadReader keeps the error of the browser's side apart from those of the disk.
type uploadReader struct {
	io.Reader
	err error
}

func (r *uploadReader) Read(data []byte) (int, error) {
	n, err := r.Reader.Read(data)
	if err != io.EOF {
		r.err = err
	}
	return n, err
}

// cleanUploadName returns the last part of a file name without characters that could be special in
// a path.
func cleanUploadName(fileName string) (string, error) {
	if fileName == "" {
		return "", &domain.ValidationError{Message: "Uploaded file must have a filename."}
	}
	name := strings.ReplaceAll(domain.Strip(filepath.Base(fileName)), `\`, "_")
	name = strings.Trim(unsafeUploadChars.ReplaceAllString(name, "_"), " .")
	if name == "" {
		return "", &domain.ValidationError{Message: "Uploaded file must have a usable filename."}
	}
	if extension := strings.ToLower(filepath.Ext(name)); !slices.Contains(importer.Extensions, extension) {
		if extension == "" {
			extension = "(none)"
		}
		allowed := strings.Join(slices.Sorted(slices.Values(importer.Extensions)), ", ")
		return "", &domain.ValidationError{
			Message: fmt.Sprintf("Unsupported import file extension: %s. Allowed: %s", extension, allowed),
		}
	}
	return name, nil
}
