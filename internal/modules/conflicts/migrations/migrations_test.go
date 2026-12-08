package migrations

import (
	"testing"

	"newmill-platform/internal/migrate"
	"newmill-platform/internal/recordkit"
)

// Every migration is in this module's range, 46001-46999, with an up and a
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
		if m.Version < 46001 || m.Version > 46999 {
			t.Errorf("version %d outside 46001-46999", m.Version)
		}
	}
	up, err := FS.ReadFile("46001_conflicts.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	down, err := FS.ReadFile("46001_conflicts.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := recordkit.CheckMigration("conflicts", 46001, string(up), string(down)); err != nil {
		t.Fatal(err)
	}
}
