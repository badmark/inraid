package web

import (
	"embed"
	"io/fs"
)

// dist holds the built Vue SPA (web/dist is copied here by the Makefile).
//
//go:embed all:dist
var distFS embed.FS

// spaFS returns the embedded SPA rooted at dist/.
func spaFS() fs.FS {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		return distFS
	}
	return sub
}
