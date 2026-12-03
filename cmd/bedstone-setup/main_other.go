//go:build !windows

package main

import (
	"fmt"
	"os"
)

// bedstone-setup installs Bedstone's own server on one machine: the
// bundled PostgreSQL, the Windows services and the folder permissions
// (main_windows.go, setup_windows.go). It runs on Windows only for now
// (Nicky, 2026-12-03): a Mac runs the window and connects to a Bedstone
// server set up on Windows. On any other system it says so and stops.
func main() {
	fmt.Fprintln(os.Stderr, "bedstone-setup: not supported on this system yet; set up the Bedstone server on Windows")
	os.Exit(2)
}
