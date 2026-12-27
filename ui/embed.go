//go:build embedui

package ui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

func init() {
	files, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	Files = files
}
