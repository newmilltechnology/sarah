package aimigrations

import (
	"testing"

	"newmill-platform/internal/migrate"
)

// The ai migrations parse, pair up and stay in the module's range.
func TestRange(t *testing.T) {
	migs, err := migrate.FromFS(FS)
	if err != nil {
		t.Fatal(err)
	}
	if len(migs) != 2 {
		t.Fatalf("%d migrations", len(migs))
	}
	for _, m := range migs {
		if m.Version < 20001 || m.Version > 20999 || m.UpSQL == "" || m.DownSQL == "" {
			t.Errorf("migration %d", m.Version)
		}
	}
}
