//go:build !windows

package main

import (
	"path/filepath"
	"runtime"
)

// dataDir is the installed data folder: on a Mac the machine's application
// support folder; elsewhere /etc/bedstone. No setup writes it on these
// systems yet (the window connects to a server set up on Windows), so an
// installer for them puts window.json there.
func dataDir() string {
	if runtime.GOOS == "darwin" {
		return filepath.Join("/Library", "Application Support", "Bedstone")
	}
	return filepath.Join("/etc", "bedstone")
}
