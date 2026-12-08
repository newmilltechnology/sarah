package migrations

import (
	"testing"

	"newmill-platform/internal/migrate"
	"newmill-platform/internal/recordkit"
)

// Every migration is in this module's range, 45001-45999, with an up and a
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
		if m.Version < 45001 || m.Version > 45999 {
			t.Errorf("version %d outside 45001-45999", m.Version)
		}
	}
	up, err := FS.ReadFile("45001_deadlines.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	down, err := FS.ReadFile("45001_deadlines.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := recordkit.CheckMigration("deadlines", 45001, string(up), string(down)); err != nil {
		t.Fatal(err)
	}
}
