package migrations

import (
	"strings"
	"testing"

	"newmill-platform/internal/migrate"
)

// Every migration is in this module's range, 21001-21999, with an up and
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
		if m.Version < 21001 || m.Version > 21999 {
			t.Errorf("version %d outside 21001-21999", m.Version)
		}
	}
}

// Every table has row level security, and the app is granted no DELETE.
func TestTablesIsolatedAndNoDelete(t *testing.T) {
	b, err := FS.ReadFile("21001_construction.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(b)
	for _, table := range []string{"construction_sites", "construction_logs", "construction_log_revisions",
		"construction_checks", "construction_hazards", "construction_notes"} {
		if !strings.Contains(sql, "ALTER TABLE "+table+" FORCE ROW LEVEL SECURITY;") {
			t.Errorf("%s has no forced row level security", table)
		}
	}
	for _, line := range strings.Split(sql, "\n") {
		l := strings.ToUpper(strings.TrimSpace(line))
		if strings.HasPrefix(l, "--") {
			continue
		}
		if strings.Contains(l, "DELETE") || strings.Contains(l, "TRUNCATE") {
			t.Errorf("migration grants or runs a delete: %s", line)
		}
	}
}
