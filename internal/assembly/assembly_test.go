package assembly_test

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"newmill-platform/internal/assembly"
	"newmill-platform/internal/assembly/builds"
	"newmill-platform/internal/build"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/module"
	"newmill-platform/internal/serverwire"
	"newmill-platform/internal/settings"
	coremigrations "newmill-platform/server/migrations"
)

// layer is one industry layer: the packages only it may link and the
// migration version ranges only its tables use.
type layer struct {
	name     string
	packages []string
	versions [][2]int64
}

var (
	clinicalLayer = layer{name: "clinical",
		packages: []string{
			"newmill-platform/internal/modules/clinical",
			"newmill-platform/internal/modules/progressnotes",
			"newmill-platform/internal/modules/claims",
			"newmill-platform/internal/modules/estimates",
			"newmill-platform/internal/wire/clinical",
			"newmill-platform/internal/wire/clinicwire",
			"newmill-platform/internal/wire/progressnotes",
			"newmill-platform/internal/wire/claims",
			"newmill-platform/internal/wire/estimates",
			"newmill-platform/internal/careteam",
		},
		versions: [][2]int64{{5001, 5999}, {9001, 9999}, {18001, 18999}, {19001, 19999}}}
	constructionLayer = layer{name: "construction",
		packages: []string{
			"newmill-platform/internal/modules/construction",
			"newmill-platform/internal/wire/construction",
		},
		versions: [][2]int64{{21001, 21999}}}
	swimLayer = layer{name: "swim",
		packages: []string{
			"newmill-platform/internal/modules/swim",
			"newmill-platform/internal/wire/swim",
		},
		versions: [][2]int64{{62001, 62999}}}
	propertyLayer = layer{name: "property",
		packages: []string{
			"newmill-platform/internal/modules/property",
			"newmill-platform/internal/wire/property",
			"newmill-platform/internal/fieldweb",
		},
		versions: [][2]int64{{10001, 10999}}}
)

// assemblyCase is one assembly as the tests see it.
type assemblyCase struct {
	name    string
	mods    []module.Module
	profile build.Profile
	full    bool
	tags    []string
	banned  []layer
}

func cases() []assemblyCase {
	var out []assemblyCase
	for _, b := range builds.All() {
		mods := b.Modules()
		// An assembly may not link a layer it does not carry.
		var banned []layer
		for _, l := range []layer{clinicalLayer, propertyLayer, constructionLayer, swimLayer} {
			if !module.Has(mods, l.name) {
				banned = append(banned, l)
			}
		}
		out = append(out, assemblyCase{b.Name, mods, b.Profile(), b.Full(), b.Tags(), banned})
	}
	return out
}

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

// Every assembly is a valid build with one industry layer at most, its
// settings register without a clash, its profile and core are the ones
// plan v2 gives it, and its database gets no table of a layer it lacks.
func TestAssemblies(t *testing.T) {
	want := map[string]struct {
		p    build.Profile
		full bool
	}{"neutral": {build.Neutral, false}, "clinic": {build.Clinic, true}, "property": {build.Property, false}, "construction": {build.Construction, false},
		// The suites (suites build, 2026-12-07): the Full core where the work is
		// health information, Lite elsewhere.
		"allied": {build.Allied, true}, "medspa": {build.MedSpa, true}, "homecare": {build.HomeCare, true}, "vet": {build.Vet, false},
		"accounting": {build.Accounting, false}, "law": {build.Law, false}, "trades": {build.Trades, false},
		"petcare": {build.PetCare, false}, "fitness": {build.Fitness, false}, "autorepair": {build.AutoRepair, false},
		"nonprofit": {build.Nonprofit, false}, "swimschool": {build.SwimSchool, false}}
	if len(want) != len(cases()) {
		t.Fatalf("%d assemblies, %d expected", len(cases()), len(want))
	}
	for _, a := range cases() {
		if err := module.Check(coremigrations.FS, a.mods); err != nil {
			t.Errorf("%s: %v", a.name, err)
			continue
		}
		if err := serverwire.CheckLayers(a.mods); err != nil {
			t.Errorf("%s: %v", a.name, err)
		}
		r := settings.NewRegistry()
		if err := r.Register(settings.CoreDefs()...); err != nil {
			t.Fatal(err)
		}
		for _, defs := range module.Settings(a.mods) {
			if err := r.Register(defs...); err != nil {
				t.Errorf("%s settings: %v", a.name, err)
			}
		}
		if w := want[a.name]; a.profile != w.p || a.full != w.full {
			t.Errorf("%s: profile %q full %v, want %q %v", a.name, a.profile, a.full, w.p, w.full)
		}
		merged, err := module.Migrations(coremigrations.FS, a.mods)
		if err != nil {
			t.Fatalf("%s: %v", a.name, err)
		}
		for _, v := range versions(t, merged) {
			for _, l := range a.banned {
				for _, r := range l.versions {
					if v >= r[0] && v <= r[1] {
						t.Errorf("%s migrates %d, a %s table", a.name, v, l.name)
					}
				}
			}
		}
	}
}

// Tags names the assembly, then one m_ tag per module.
func TestTags(t *testing.T) {
	got := assembly.Tags("SYNTH", []module.Module{{Name: "zeta"}, {Name: "alpha"}}, "scanning")
	want := []string{"assembly", "a_SYNTH", "m_alpha", "m_scanning", "m_zeta"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Tags = %v, want %v", got, want)
	}
	for _, a := range cases() {
		if len(a.tags) != 2+len(a.mods)+windowOnly(a.full) {
			t.Errorf("%s tags %v", a.name, a.tags)
		}
	}
}

// windowOnly is the window-only modules an assembly carries: the scanner's
// window on the Lite core; none on the Full core, as in the clinic.
func windowOnly(full bool) int {
	if full {
		return 0
	}
	return 1
}

// repoRoot finds the module root, or skips.
func repoRoot(t *testing.T) (goTool, root string) {
	t.Helper()
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go tool not on PATH: cannot build the assemblies")
	}
	root, err = filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Skipf("no go.mod at %s: cannot build the assemblies", root)
	}
	return goTool, root
}

func run(t *testing.T, goTool, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command(goTool, args...)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// Each assembly's server binary, built with its full tag set, links no
// package of a layer it lacks: those modules are gone, not switched off.
func TestServerLinksOnlyItsLayer(t *testing.T) {
	goTool, root := repoRoot(t)
	for _, a := range cases() {
		out := run(t, goTool, root, "list", "-deps", "-tags", strings.Join(a.tags, ","), "newmill-platform/cmd/server")
		for _, line := range strings.Split(out, "\n") {
			pkg := strings.TrimSpace(line)
			for _, l := range a.banned {
				for _, b := range l.packages {
					if pkg == b || strings.HasPrefix(pkg, b+"/") {
						t.Errorf("the %s server links %s (%s layer)", a.name, pkg, l.name)
					}
				}
			}
		}
	}
}

// The server, the window and the installer's setup each vet and build
// with every assembly's full tag set.
func TestAssembliesBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: the assembly builds are skipped")
	}
	goTool, root := repoRoot(t)
	out := t.TempDir()
	for _, a := range cases() {
		tags := strings.Join(a.tags, ",")
		for _, pkg := range []string{"./cmd/server", "./client", "./cmd/bedstone-setup"} {
			run(t, goTool, root, "vet", "-tags", tags, pkg)
			run(t, goTool, root, "build", "-tags", tags, "-o", filepath.Join(out, a.name+"-"+filepath.Base(pkg)+".exe"), pkg)
		}
	}
}

// TestMacBuild: everything but the window vets for macOS, and the server
// and setup build for it (CLAUDE.md: build so macOS is a packaging job).
// The window is left out: its Wails side needs a Mac to check.
func TestMacBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: the macOS check is skipped")
	}
	goTool, root := repoRoot(t)
	list := exec.Command(goTool, "list", "./...")
	list.Dir = root
	list.Env = append(os.Environ(), "GOOS=darwin", "GOARCH=arm64")
	out, err := list.Output()
	if err != nil {
		t.Fatalf("go list for darwin: %v", err)
	}
	var pkgs []string
	for _, p := range strings.Fields(string(out)) {
		if p != "newmill-platform/client" {
			pkgs = append(pkgs, p)
		}
	}
	darwin := func(args ...string) {
		t.Helper()
		cmd := exec.Command(goTool, args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GOOS=darwin", "GOARCH=arm64")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("GOOS=darwin go %s: %v\n%s", args[0], err, b)
		}
	}
	darwin(append([]string{"vet"}, pkgs...)...)
	dir := t.TempDir()
	darwin("build", "-o", filepath.Join(dir, "server"), "./cmd/server")
	darwin("build", "-o", filepath.Join(dir, "setup"), "./cmd/bedstone-setup")
}
