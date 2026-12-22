//go:build webui

// Package web holds the built WebUI for the program.
package web

import (
	"embed"
	"io/fs"
)

// The pattern also matches index.html, the source of the page, so that the program compiles when
// the WebUI is not built.
//
//go:embed all:[di]*
var files embed.FS

// Build returns the built WebUI, or nil when "npm run build" did not run before the compiler.
func Build() fs.FS {
	if _, err := fs.Stat(files, "dist/index.html"); err != nil {
		return nil
	}
	build, err := fs.Sub(files, "dist")
	if err != nil {
		panic(err) // The path is valid.
	}
	return build
}
