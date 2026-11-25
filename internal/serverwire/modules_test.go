package serverwire

import (
	"io/fs"
	"testing"

	"newmill-platform/internal/allmigrations"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/module"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
	coremigrations "newmill-platform/server/migrations"
)

func versions(t *testing.T, f fs.FS) []int64 {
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

// Every assembly is a valid build, and the build that carries every module
// migrates exactly what allmigrations does.
func TestAssemblies(t *testing.T) {
	for name, mods := range map[string][]module.Module{"all": All(), "neutral": Neutral()} {
		if err := module.Check(coremigrations.FS, mods); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		r := settings.NewRegistry()
		for _, defs := range module.Settings(mods) {
			if err := r.Register(defs...); err != nil {
				t.Errorf("%s settings: %v", name, err)
			}
		}
	}
	all, err := module.Migrations(coremigrations.FS, All())
	if err != nil {
		t.Fatal(err)
	}
	want, err := allmigrations.FS()
	if err != nil {
		t.Fatal(err)
	}
	a, w := versions(t, all), versions(t, want)
	if len(a) != len(w) {
		t.Fatalf("All migrates %d versions, allmigrations %d", len(a), len(w))
	}
	for i := range a {
		if a[i] != w[i] {
			t.Fatalf("version %d differs: %d vs %d", i, a[i], w[i])
		}
	}
	neutral, err := module.Migrations(coremigrations.FS, Neutral())
	if err != nil {
		t.Fatal(err)
	}
	if got, core := versions(t, neutral), versions(t, coremigrations.FS); len(got) != len(core) {
		t.Errorf("the neutral build migrates %d versions, the core has %d", len(got), len(core))
	}
}

// testJobs is the jobs of the build that carries every module, without a
// database: modules whose services are missing give jobs that do nothing.
func testJobs(deps server.Deps) []server.Job {
	return (&Wired{ctx: &module.Context{}, mods: All()}).Jobs(deps)
}

// A build carrying both industry layers is refused; one layer, or none, is
// not. (All still carries both: see CheckLayers.)
func TestCheckLayers(t *testing.T) {
	clinical, property := module.Module{Name: "clinical"}, module.Module{Name: "property"}
	if err := CheckLayers([]module.Module{CustomersModule(), clinical, property}); err != ErrLayersClash {
		t.Errorf("both layers = %v, want ErrLayersClash", err)
	}
	for _, mods := range [][]module.Module{{clinical}, {property}, nil} {
		if err := CheckLayers(mods); err != nil {
			t.Errorf("CheckLayers(%v) = %v", mods, err)
		}
	}
}
