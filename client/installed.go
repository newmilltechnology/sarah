package main

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"time"
)

// windowSettings is what an installed copy keeps in window.json (written by
// bedstone-setup): no secret.
type windowSettings struct {
	ServerURL string `json:"server_url"`
	Cert      string `json:"cert"`
	ClinicID  string `json:"clinic_id"`
}

// dataDir is the installed data folder.
func dataDir() string {
	base := os.Getenv("ProgramData")
	if base == "" {
		base = `C:\ProgramData`
	}
	return filepath.Join(base, "Bedstone")
}

// loadSettings reads window.json from dir.
func loadSettings(dir string) (windowSettings, error) {
	b, err := os.ReadFile(filepath.Join(dir, "window.json"))
	if err != nil {
		return windowSettings{}, err
	}
	var s windowSettings
	if err := json.Unmarshal(b, &s); err != nil || s.ServerURL == "" || s.Cert == "" {
		return windowSettings{}, errors.New("window settings are incomplete")
	}
	return s, nil
}

// serverListening reports whether something accepts connections at addr.
func serverListening(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// waitForServer waits up to wait for the installed server, which runs as
// the BedstoneServer Windows service and starts with Windows. The window
// never starts it and never reads its secrets.
func waitForServer(addr string, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for !serverListening(addr) {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(250 * time.Millisecond)
	}
	return true
}
