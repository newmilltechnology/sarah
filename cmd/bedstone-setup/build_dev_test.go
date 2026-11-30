//go:build !assembly

package main

import (
	"testing"

	"newmill-platform/internal/allmigrations"
)

// With no assembly tag (development), setup migrates every module, as
// before, and makes the synthetic clinic.
func TestDevelopmentSetupMigratesEverything(t *testing.T) {
	got, err := buildMigrations()
	if err != nil {
		t.Fatal(err)
	}
	all, err := allmigrations.FS()
	if err != nil {
		t.Fatal(err)
	}
	if a, b := migrationVersions(t, got), migrationVersions(t, all); len(a) != len(b) {
		t.Fatalf("development setup migrates %d versions, allmigrations %d", len(a), len(b))
	}
	if buildBusiness != "clinic" {
		t.Fatalf("development seed is a %q", buildBusiness)
	}
}
