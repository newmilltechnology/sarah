//go:build !assembly || a_clinic

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunRefusesBeforeTheDatabase(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "creds.txt")
	if err := os.WriteFile(out, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	var printed bytes.Buffer
	if err := run(context.Background(), filepath.Join(dir, "missing.env"), out, time.UTC, time.Now(), &printed); err == nil ||
		!strings.Contains(printed.String(), "refused") {
		t.Fatalf("run over an existing file = %v, %q", err, printed.String())
	}
	printed.Reset()
	if err := run(context.Background(), filepath.Join(dir, "missing.env"), filepath.Join(dir, "new.txt"), time.UTC, time.Now(), &printed); err == nil ||
		printed.String() != "failed: load env file\n" {
		t.Fatalf("run without an env file = %v, %q", err, printed.String())
	}
}
