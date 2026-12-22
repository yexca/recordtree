package transfer

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// numberedName is a name that MEGAcmd gives a file when the name itself is taken.
var numberedName = regexp.MustCompile(`^(.*) \(\d+\)(\.[^.]*)?$`)

// numbered returns the name for the nth file with the same name, as MEGAcmd does.
func numbered(name string, n int) string {
	if n == 0 {
		return name
	}
	extension := filepath.Ext(name)
	return fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, extension), n, extension)
}

// isPartial reports whether a file in the folder of a link is one that MEGAcmd has not finished.
func isPartial(name string) bool { return strings.HasPrefix(name, ".getxfer.") }

// seed gives MEGAcmd the files of the output folder that can be the one of the link, so that it
// skips a file that is there already. They are hard links and need no space. Where the file system
// has none, MEGAcmd downloads the file again.
func (f *fetch) seed() {
	if f.link.SizeBytes == 0 {
		return
	}
	entries, err := os.ReadDir(f.output)
	if err != nil {
		return
	}
	// A second file with the same name gets a number, which depends on the numbers in use.
	names := map[string]bool{}
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() && info.Size() == f.link.SizeBytes {
			names[numberedName.ReplaceAllString(entry.Name(), "$1$2")] = true
		}
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.Type().IsRegular() && names[numberedName.ReplaceAllString(name, "$1$2")] &&
			os.Link(filepath.Join(f.output, name), filepath.Join(f.folder, name)) == nil {
			f.seeds = append(f.seeds, name)
		}
	}
}

// removeSeeds removes what seed added, except a file that is gone from the output folder.
func (f *fetch) removeSeeds() {
	for _, name := range f.seeds {
		seed := filepath.Join(f.folder, name)
		if isSameFile(seed, filepath.Join(f.output, name)) {
			os.Remove(seed)
		}
	}
}

// place moves the complete files of a folder to another one and keeps every file that is there.
func (f *fetch) place(from, to string) error {
	entries, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		switch source := filepath.Join(from, entry.Name()); {
		case entry.IsDir():
			target, err := makeFolder(to, entry.Name())
			if err != nil {
				return err
			}
			if err := f.place(source, target); err != nil {
				return err
			}
			os.Remove(source) // Fails unless it is empty.
		case !isPartial(entry.Name()):
			name, err := placeFile(source, to, entry.Name())
			if err != nil {
				return err
			}
			if name != entry.Name() {
				f.write(fmt.Sprintf("Another file has the name %s, so the new one is %s.\n", entry.Name(), name))
			}
		}
	}
	return nil
}

// makeFolder returns the folder with a name, or with a numbered name when a file has the name.
func makeFolder(parent, name string) (string, error) {
	for n := 0; ; n++ {
		path := filepath.Join(parent, numbered(name, n))
		err := os.Mkdir(path, 0o777)
		if info, statErr := os.Stat(path); statErr == nil && info.IsDir() {
			return path, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
}

// placeFile moves a file to a folder and returns its new name. As in MEGAcmd, a file that is there
// already does not come twice, and one with other content gets a number.
func placeFile(source, folder, name string) (string, error) {
	for n := 0; ; n++ {
		target := filepath.Join(folder, numbered(name, n))
		err := move(source, target)
		if err == nil {
			return numbered(name, n), nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
		same := isSameFile(source, target)
		if !same && n == 0 {
			if same, err = isCopy(source, target); err != nil {
				return "", err
			}
		}
		if same {
			return name, os.Remove(source)
		}
	}
}

// move renames a file without replacing another one, which is os.ErrExist.
func move(source, target string) error {
	err := os.Link(source, target)
	switch {
	case err == nil:
		os.Remove(source) // The next attempt removes it otherwise.
		return nil
	case errors.Is(err, os.ErrExist):
		return err
	}
	return moveWithoutLink(source, target)
}

// moveWithoutLink is move for a file system without hard links. An empty file reserves the name.
func moveWithoutLink(source, target string) error {
	reserved, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
	if err != nil {
		return err
	}
	reserved.Close()
	if err := os.Rename(source, target); err != nil {
		os.Remove(target)
		return err
	}
	return nil
}

func isSameFile(a, b string) bool {
	infoA, errA := os.Lstat(a)
	infoB, errB := os.Lstat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// isCopy reports whether two files have the same time and content. MEGAcmd compares the same, with
// samples of the content and this tolerance for the time.
func isCopy(a, b string) (bool, error) {
	infoA, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	infoB, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	if !infoB.Mode().IsRegular() || infoA.Size() != infoB.Size() || infoA.ModTime().Sub(infoB.ModTime()).Abs() > 2*time.Second {
		return false, nil
	}
	fileA, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer fileA.Close()
	fileB, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer fileB.Close()
	readerA, readerB := bufio.NewReaderSize(fileA, 1<<20), bufio.NewReaderSize(fileB, 1<<20)
	for {
		byteA, err := readerA.ReadByte()
		if err == io.EOF {
			return true, nil // The sizes are equal.
		}
		if err != nil {
			return false, err
		}
		byteB, err := readerB.ReadByte()
		if err != nil {
			return false, err
		}
		if byteA != byteB {
			return false, nil
		}
	}
}

// clean removes the folder of the link unless files are left in it. complete also removes partial
// files, which a complete download no longer needs.
func (f *fetch) clean(folder string, complete bool) {
	entries, _ := os.ReadDir(folder)
	for _, entry := range entries {
		path := filepath.Join(folder, entry.Name())
		if entry.IsDir() {
			f.clean(path, complete)
		} else if complete && isPartial(entry.Name()) {
			os.Remove(path)
		}
	}
	os.Remove(folder) // Fails unless it is empty.
}
