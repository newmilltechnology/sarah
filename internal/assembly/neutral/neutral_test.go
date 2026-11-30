package neutral

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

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

// The neutral assembly is a valid build and migrates exactly the core's
// versions: a neutral database gets core tables only.
func TestAssemblyNeutral(t *testing.T) {
	mods := Modules()
	if err := module.Check(coremigrations.FS, mods); err != nil {
		t.Fatalf("neutral: %v", err)
	}
	r := settings.NewRegistry()
	for _, defs := range module.Settings(mods) {
		if err := r.Register(defs...); err != nil {
			t.Fatalf("neutral settings: %v", err)
		}
	}
	neutral, err := module.Migrations(coremigrations.FS, mods)
	if err != nil {
		t.Fatal(err)
	}
	got, core := versions(t, neutral), versions(t, coremigrations.FS)
	if len(got) != len(core) {
		t.Fatalf("the neutral build migrates %d versions, the core has %d", len(got), len(core))
	}
	for i := range got {
		if got[i] != core[i] {
			t.Fatalf("version %d differs: %d vs %d", i, got[i], core[i])
		}
	}
}

// banned lists what a neutral server binary must not link: module
// packages, module wiring, and the module-only core packages.
var banned = []string{
	"newmill-platform/internal/modules/",
	"newmill-platform/internal/wire/",
	"newmill-platform/internal/careteam",
	"newmill-platform/internal/notify",
	"newmill-platform/internal/fieldweb",
	"newmill-platform/internal/customerweb",
}

// allowed names the one wiring package the core may link.
const allowed = "newmill-platform/internal/wire/wireutil"

// linkedOK reports whether a package a neutral build may link.
func linkedOK(pkg string) (ok bool, by string) {
	for _, b := range banned {
		if pkg == strings.TrimSuffix(b, "/") || strings.HasPrefix(pkg, b) {
			if strings.HasPrefix(pkg, allowed) {
				return true, ""
			}
			return false, b
		}
	}
	return true, ""
}

// TestNeutralBinaryLinksNoModule runs go list over the neutral server
// binary and fails if any module's package is linked. The portal, the
// video visits, the field worker's and the resident's sign-in and every
// module's wiring must be gone, not merely switched off.
func TestNeutralBinaryLinksNoModule(t *testing.T) {
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go tool not on PATH: cannot list the neutral build's packages")
	}
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Skipf("no go.mod at %s: cannot list the neutral build's packages", root)
	}
	cmd := exec.Command(goTool, "list", "-deps", "-tags", "neutral", "newmill-platform/cmd/server")
	cmd.Dir = root
	stdout, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -deps -tags neutral newmill-platform/cmd/server: %v", err)
	}
	var bad []string
	for _, line := range strings.Split(string(stdout), "\n") {
		pkg := strings.TrimSpace(line)
		if pkg == "" {
			continue
		}
		if ok, by := linkedOK(pkg); !ok {
			bad = append(bad, pkg+" (under "+by+")")
		}
	}
	if len(bad) > 0 {
		t.Fatalf("the neutral server binary links module code:\n%s", strings.Join(bad, "\n"))
	}
}
