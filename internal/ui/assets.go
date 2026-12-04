package ui

import (
	"embed"
	"io/fs"
)

//go:embed assets
var assetsFS embed.FS

func Assets() fs.FS {
	sub, err := fs.Sub(assetsFS, "assets")
	if err != nil {
		return assetsFS
	}
	return sub
}
