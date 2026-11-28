package migrations

import (
	"slices"
	"testing"

	"newmill-platform/internal/migrate"
	customersmigrations "newmill-platform/internal/modules/customers/migrations"
	coremigrations "newmill-platform/server/migrations"
)

// TestVersionsAndMerge checks that the clinical layer's files are 18001 to
// 18004, each with up and down SQL, and that they merge after the core's and
// the customers module's files, whose clients table they reference.
func TestVersionsAndMerge(t *testing.T) {
	migs, err := migrate.FromFS(FS)
	if err != nil {
		t.Fatalf("migrate.FromFS(FS): %v", err)
	}
	var own []int64
	for _, m := range migs {
		if m.UpSQL == "" || m.DownSQL == "" {
			t.Errorf("version %d (%s) lacks up or down SQL", m.Version, m.Name)
		}
		own = append(own, m.Version)
	}
	if want := []int64{18001, 18002, 18003, 18004}; !slices.Equal(own, want) {
		t.Fatalf("versions = %v, want %v", own, want)
	}
	merged, err := migrate.Merge(coremigrations.FS, customersmigrations.FS, FS)
	if err != nil {
		t.Fatalf("migrate.Merge: %v", err)
	}
	all, err := migrate.FromFS(merged)
	if err != nil {
		t.Fatalf("migrate.FromFS(merged): %v", err)
	}
	if got := all[len(all)-1].Version; got != 18004 {
		t.Errorf("last merged version = %d, want 18004", got)
	}
}
