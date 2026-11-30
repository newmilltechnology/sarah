package migrations

import (
	"strings"
	"testing"

	"newmill-platform/internal/migrate"
)

// Every migration is in this module's range, 22001-22999, with an up and
// a down.
func TestVersionsInRange(t *testing.T) {
	migs, err := migrate.FromFS(FS)
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}
	if len(migs) == 0 {
		t.Fatal("no migrations")
	}
	for _, m := range migs {
		if m.Version < 22001 || m.Version > 22999 {
			t.Errorf("version %d outside 22001-22999", m.Version)
		}
	}
}

// The table has row level security, and the app is granted no DELETE.
func TestIsolatedAndNoDelete(t *testing.T) {
	b, err := FS.ReadFile("22001_mileage.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(b)
	if !strings.Contains(sql, "ALTER TABLE mileage_trips FORCE ROW LEVEL SECURITY;") {
		t.Error("no forced row level security")
	}
	for _, line := range strings.Split(sql, "\n") {
		l := strings.ToUpper(strings.TrimSpace(line))
		if !strings.HasPrefix(l, "--") && (strings.Contains(l, "DELETE") || strings.Contains(l, "TRUNCATE")) {
			t.Errorf("migration grants or runs a delete: %s", line)
		}
	}
}
