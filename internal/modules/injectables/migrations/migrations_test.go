package migrations

import (
	"testing"

	"newmill-platform/internal/migrate"
	"newmill-platform/internal/recordkit"
)

// Every migration is in this module's range, 47001-47999, with an up and a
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
		if m.Version < 47001 || m.Version > 47999 {
			t.Errorf("version %d outside 47001-47999", m.Version)
		}
	}
	up, err := FS.ReadFile("47001_injectables.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	down, err := FS.ReadFile("47001_injectables.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := recordkit.CheckMigration("injectables", 47001, string(up), string(down)); err != nil {
		t.Fatal(err)
	}
}
