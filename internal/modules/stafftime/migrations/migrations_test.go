package migrations

import (
	"testing"

	"newmill-platform/internal/migrate"
)

// Every migration is in this module's range, 12001-12999, with an up and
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
		if m.Version < 12001 || m.Version > 12999 {
			t.Errorf("version %d outside 12001-12999", m.Version)
		}
	}
}
