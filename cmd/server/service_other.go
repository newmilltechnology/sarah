//go:build !windows

package main

// runAsService is Windows-only; elsewhere the server always runs in the
// foreground.
func runAsService(opts options) (bool, error) { return false, nil }
