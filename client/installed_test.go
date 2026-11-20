package main

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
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

func TestWaitForServer(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no loopback listener")
	}
	defer l.Close()
	if !waitForServer(l.Addr().String(), time.Second) {
		t.Fatal("a listening server was not found")
	}
	if waitForServer("127.0.0.1:1", 300*time.Millisecond) {
		t.Fatal("a missing server was found")
	}
}
