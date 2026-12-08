package migrations

import (
	"testing"

	"newmill-platform/internal/migrate"
	"newmill-platform/internal/recordkit"
)

// Every migration is in this module's range, 42001-42999, with an up and a
// down, and the table is the record kit's, unchanged.
func TestVersionsInRangeAndKitTable(t *testing.T) {
	migs, err := migrate.FromFS(FS)
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}
	if len(migs) != 1 {
		t.Fatalf("%d migrations, want 1", len(migs))
	}
	for _, m := range migs {
		if m.Version < 42001 || m.Version > 42999 {
			t.Errorf("version %d outside 42001-42999", m.Version)
		}
	}
	up, err := FS.ReadFile("42001_inspections.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	down, err := FS.ReadFile("42001_inspections.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := recordkit.CheckMigration("inspections", 42001, string(up), string(down)); err != nil {
		t.Fatal(err)
	}
}
