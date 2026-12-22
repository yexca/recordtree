// Package internal_test checks the direction of the dependencies that
// docs/maintainer-guide/architecture.md describes.
package internal_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/yexca/recordtree/"

// layers lists the imports that belong to some packages only. A path also stands for the packages
// below it. The compiler refuses import cycles, so domain and config need no entry.
var layers = []struct {
	path    string
	users   []string
	instead string // What to do in any other package.
}{
	{"os/exec", []string{"internal/mega"}, "run MEGAcmd through internal/mega"},
	{"database/sql", []string{"internal/store"}, "add the statement to internal/store"},
	{"modernc.org/sqlite", []string{"internal/store"}, "add the statement to internal/store"},
	{module + "internal/store", []string{"internal/app", "internal/importer", "internal/transfer"}, "call internal/app"},
	{module + "internal/mega", []string{"internal/app", "internal/transfer"}, "call internal/app"},
	{module + "internal/transfer", []string{"internal/app"}, "call internal/app"},
	{module + "internal/workbook", []string{"internal/importer"}, "call internal/importer"},
	// The file picker of the CLI needs the file name extensions, and nothing else.
	{module + "internal/importer", []string{"internal/app", "internal/cli"}, "call internal/app"},
	{module + "internal/jobs", []string{"internal/httpapi"}, "keep background jobs in internal/httpapi"},
	{module + "internal/app", []string{"internal/cli", "internal/httpapi"}, "pass what is needed down as arguments"},
	{module + "internal/httpapi", []string{"internal/cli"}, "move shared behavior to internal/app"},
	{module + "internal/cli", []string{"cmd"}, "move shared behavior to internal/app"},
}

func TestLayers(t *testing.T) {
	files := 0
	for _, root := range []string{"cmd", "internal"} {
		err := fs.WalkDir(os.DirFS(".."), root, func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				// Packages such as megatest only support tests, which may reach into any layer.
				if strings.HasSuffix(name, "test") {
					return fs.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			files++
			checkImports(t, name)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files == 0 {
		t.Error("found no Go files to check")
	}
}

func checkImports(t *testing.T, name string) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", filepath.FromSlash(name)), nil, parser.ImportsOnly)
	if err != nil {
		t.Error(err)
		return
	}
	for _, spec := range file.Imports {
		imported, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			t.Error(err)
			continue
		}
		for _, layer := range layers {
			own := strings.TrimPrefix(layer.path, module)
			if !within(imported, layer.path) || within(path.Dir(name), own) {
				continue
			}
			if !slices.ContainsFunc(layer.users, func(user string) bool { return within(path.Dir(name), user) }) {
				t.Errorf("%s imports %s, which only %s may import: %s",
					name, imported, strings.Join(layer.users, ", "), layer.instead)
			}
		}
	}
}

// within reports whether name is the package parent or one below it.
func within(name, parent string) bool {
	return name == parent || strings.HasPrefix(name, parent+"/")
}
