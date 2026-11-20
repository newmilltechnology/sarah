package main

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadSettings(t *testing.T) {
	dir := t.TempDir()
	if _, err := loadSettings(dir); err == nil {
		t.Fatal("missing settings loaded")
	}
	_ = os.WriteFile(filepath.Join(dir, "window.json"), []byte(`{"server_url":"https://127.0.0.1:8443","cert":"c.pem","clinic_id":"SYNTH"}`), 0o644)
	s, err := loadSettings(dir)
	if err != nil || s.ClinicID != "SYNTH" || s.Cert != "c.pem" {
		t.Fatalf("settings = %+v, %v", s, err)
	}
	_ = os.WriteFile(filepath.Join(dir, "window.json"), []byte(`{"clinic_id":"SYNTH"}`), 0o644)
	if _, err := loadSettings(dir); err == nil {
		t.Fatal("incomplete settings loaded")
	}
}

func TestStartServerUsesARunningOne(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no loopback listener")
	}
	defer l.Close()
	cmd, err := startServer(t.TempDir(), t.TempDir(), l.Addr().String())
	if err != nil || cmd != nil {
		t.Fatalf("startServer with one running = %v, %v", cmd, err)
	}
	if _, err := startServer(t.TempDir(), t.TempDir(), "127.0.0.1:1"); err == nil {
		t.Fatal("startServer without a server binary succeeded")
	}
}
