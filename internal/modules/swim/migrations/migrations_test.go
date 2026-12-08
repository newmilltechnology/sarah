package migrations

import (
	"strings"
	"testing"

	"newmill-platform/internal/migrate"
)

// Every migration is in this module's range, 62001-62999, with an up and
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
		if m.Version < 62001 || m.Version > 62999 {
			t.Errorf("version %d outside 62001-62999", m.Version)
		}
	}
}

// Every table has row level security, and the app may never delete.
func TestIsolatedAndNeverDeleted(t *testing.T) {
	b, err := FS.ReadFile("62001_swim.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(b)
	for _, table := range []string{"swim_programmes", "swim_levels", "swim_skills", "swim_swimmers", "swim_marks", "swim_moves"} {
		if !strings.Contains(sql, "ALTER TABLE "+table+" FORCE ROW LEVEL SECURITY;") {
			t.Errorf("%s: no forced row level security", table)
		}
	}
	if strings.Contains(sql, "UPDATE ON swim_marks") || !strings.Contains(sql, "GRANT SELECT, INSERT ON swim_marks, swim_moves TO newmill_app;") {
		t.Error("marks and moves must be insert-only")
	}
	for _, line := range strings.Split(sql, "\n") {
		l := strings.ToUpper(strings.TrimSpace(line))
		if strings.HasPrefix(l, "--") {
			continue
		}
		if strings.Contains(l, "DELETE") || strings.Contains(l, "TRUNCATE") {
			t.Errorf("migration grants a delete: %s", line)
		}
	}
}
