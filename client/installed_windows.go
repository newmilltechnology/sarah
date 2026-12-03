package main

import (
	"os"
	"path/filepath"
)

// dataDir is the installed data folder: %ProgramData%\Bedstone, where
// bedstone-setup writes window.json.
func dataDir() string {
	base := os.Getenv("ProgramData")
	if base == "" {
		base = `C:\ProgramData`
	}
	return filepath.Join(base, "Bedstone")
}
