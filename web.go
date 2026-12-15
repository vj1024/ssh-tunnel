// Package sshtunnel exposes the built web UI for embedding by the shells.
package sshtunnel

import (
	"embed"
	"io/fs"
)

//go:embed all:ui/dist
var assets embed.FS

// WebAssets returns the built web UI.
func WebAssets() (fs.FS, error) {
	return fs.Sub(assets, "ui/dist")
}
