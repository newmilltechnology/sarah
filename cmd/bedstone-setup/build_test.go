package main

import (
	"io/fs"
	"sort"
	"testing"

	"newmill-platform/internal/assembly/clinic"
	"newmill-platform/internal/assembly/construction"
	"newmill-platform/internal/assembly/neutral"
	"newmill-platform/internal/assembly/property"
	"newmill-platform/internal/assembly/swimschool"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/module"
	coremigrations "newmill-platform/server/migrations"
)

func migrationVersions(t *testing.T, f fs.FS) []int64 {
	t.Helper()
	migs, err := migrate.FromFS(f)
	if err != nil {
		t.Fatal(err)
	}
	var out []int64
	for _, m := range migs {
		out = append(out, m.Version)
	}
	return out
}

// For each assembly, the migrations a setup built with its tags applies
// are exactly the core's and those of the assembly's modules.
func TestSetupMigratesItsAssemblyOnly(t *testing.T) {
	for name, mods := range map[string][]module.Module{"neutral": neutral.Modules(), "clinic": clinic.Modules(), "property": property.Modules(), "construction": construction.Modules(), "swimschool": swimschool.Modules()} {
		got, err := assemblyMigrations(mods)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want := migrationVersions(t, coremigrations.FS)
		for _, m := range mods {
			if m.Migrations != nil {
				want = append(want, migrationVersions(t, m.Migrations)...)
			}
		}
		sort.Slice(want, func(i, j int) bool { return want[i] < want[j] })
		have := migrationVersions(t, got)
		if len(have) != len(want) {
			t.Fatalf("%s: %d versions, want %d", name, len(have), len(want))
		}
		for i := range have {
			if have[i] != want[i] {
				t.Fatalf("%s: version %d is %d, want %d", name, i, have[i], want[i])
			}
		}
	}
}
