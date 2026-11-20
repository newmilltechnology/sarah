package main

import (
	"testing"

	"newmill-platform/internal/identity/keys"
	"newmill-platform/internal/serverwire"
)

func TestParseOptionsDefaults(t *testing.T) {
	opts, err := parseOptions(nil)
	if err != nil {
		t.Fatal(err)
	}
	if opts.Env != ".env" {
		t.Fatalf("env = %q", opts.Env)
	}
	if opts.Addr != "127.0.0.1:8443" {
		t.Fatalf("addr = %q", opts.Addr)
	}
	if opts.Certs != "dev/certs" {
		t.Fatalf("certs = %q", opts.Certs)
	}
}

func TestParseOptionsFlags(t *testing.T) {
	opts, err := parseOptions([]string{"-env", "synth.env", "-addr", "127.0.0.1:9443", "-certs", "synth/certs"})
	if err != nil {
		t.Fatal(err)
	}
	if opts.Env != "synth.env" || opts.Addr != "127.0.0.1:9443" || opts.Certs != "synth/certs" {
		t.Fatalf("opts = %+v", opts)
	}
}

func TestValidateAddr(t *testing.T) {
	ok := []string{"127.0.0.1:8443", "127.0.0.1:1", "127.0.0.1:65535"}
	for _, addr := range ok {
		if err := validateAddr(addr); err != nil {
			t.Fatalf("%q rejected: %v", addr, err)
		}
	}
	bad := []string{"localhost:8443", "0.0.0.0:8443", "127.0.0.2:8443", "127.0.0.1", ":8443"}
	for _, addr := range bad {
		if err := validateAddr(addr); err == nil {
			t.Fatalf("%q accepted", addr)
		}
	}
}

func TestKeyRelyingPartyBuilds(t *testing.T) {
	if serverwire.KeyRPID != "wails.localhost" || serverwire.KeyOrigin != "http://wails.localhost" {
		t.Fatalf("relying party = %q, %q", serverwire.KeyRPID, serverwire.KeyOrigin)
	}
	if _, err := keys.NewRelyingParty(serverwire.KeyRPID, []string{serverwire.KeyOrigin}); err != nil {
		t.Fatalf("NewRelyingParty: %v", err)
	}
}

func TestBackupManagerNeedsEveryKey(t *testing.T) {
	if _, ok := backupManager(map[string]string{}); ok {
		t.Fatal("a development configuration got backups")
	}
	env := map[string]string{
		envBackupKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", envPgBin: `C:\pg\bin`,
		envBackupDSN: "postgres://o@127.0.0.1/b", envDataDir: t.TempDir(), envClinicID: "SYNTH",
	}
	if _, ok := backupManager(env); !ok {
		t.Fatal("a full configuration got no backups")
	}
	env[envBackupKey] = "short"
	if _, ok := backupManager(env); ok {
		t.Fatal("a bad key was accepted")
	}
}
