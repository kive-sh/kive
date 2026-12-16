// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"embed"
	"io/fs"
)

//go:embed ui/*
var uiContent embed.FS

// UIAssets returns the embedded server UI filesystem (ui/ root).
func UIAssets() (fs.FS, error) {
	return fs.Sub(uiContent, "ui")
}
