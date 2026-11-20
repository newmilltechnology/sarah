package main

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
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

// startServer starts the installed server next to the window when nothing
// listens at addr yet, and waits up to 15 seconds for it. A server already
// running (a later build runs it as a service) is used as it is.
func startServer(exeDir, dir, addr string) (*exec.Cmd, error) {
	if serverListening(addr) {
		return nil, nil
	}
	cmd := exec.Command(filepath.Join(exeDir, "bedstone-server.exe"),
		"-env", filepath.Join(dir, "bedstone.env"),
		"-certs", filepath.Join(dir, "certs"),
		"-addr", addr)
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		return nil, errors.New("start the server")
	}
	deadline := time.Now().Add(15 * time.Second)
	for !serverListening(addr) {
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			return nil, errors.New("the server did not start")
		}
		time.Sleep(200 * time.Millisecond)
	}
	return cmd, nil
}
