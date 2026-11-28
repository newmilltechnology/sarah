package all

import (
	"io/fs"
	"testing"

	"newmill-platform/internal/allmigrations"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/module"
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

// The assembly that carries every module is a valid build, declares no
// clashing settings, and migrates exactly what allmigrations does.
// (Moved here from serverwire's TestAssemblies.)
func TestAssemblyAll(t *testing.T) {
	mods := Modules()
	if err := module.Check(coremigrations.FS, mods); err != nil {
		t.Fatalf("all: %v", err)
	}
	r := settings.NewRegistry()
	for _, defs := range module.Settings(mods) {
		if err := r.Register(defs...); err != nil {
			t.Fatalf("all settings: %v", err)
		}
	}
	all, err := module.Migrations(coremigrations.FS, mods)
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
}

// The order invariants the wiring tests relied on.
func TestAssemblyOrder(t *testing.T) {
	mods := Modules()
	at := map[string]int{}
	for i, m := range mods {
		if _, dup := at[m.Name]; dup {
			t.Fatalf("%s is in the assembly twice", m.Name)
		}
		at[m.Name] = i + 1
	}
	if len(mods) < 2 || mods[0].Name != "reporting" || mods[1].Name != "ai" {
		t.Fatalf("ai is not right after reporting")
	}
	if at["forms"] == 0 || at["forms"] < at["documents"] || at["forms"] < at["portal"] {
		t.Fatalf("forms must come after documents and the portal: %v", at)
	}
	for _, need := range []string{"payments", "documents"} {
		if n, ok := at[need]; !ok || n > at["invoicing"] {
			t.Fatalf("invoicing comes before %s", need)
		}
	}
	for _, name := range []string{"documents", "messaging", "invoicing", "portal", "property"} {
		if at[name] == 0 {
			t.Fatalf("%s is not in the full build", name)
		}
	}
	for _, m := range mods {
		if m.Name != "portal" {
			continue
		}
		if m.Data == nil || m.Jobs == nil || m.Start == nil {
			t.Fatal("All carries the portal without its hooks")
		}
	}
}
