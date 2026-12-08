package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"newmill-platform/internal/assembly/clinic"
	"newmill-platform/internal/assembly/construction"
	"newmill-platform/internal/assembly/neutral"
	"newmill-platform/internal/assembly/property"
	"newmill-platform/internal/assembly/swimschool"
	"newmill-platform/internal/module"
)

// The installer script's tags come from the Go assembly: the helper it
// runs prints, for each build, "assembly", "a_<build>" and one m_ tag per
// module the assembly lists, and the script runs this helper.
func TestInstallerTagsComeFromTheAssembly(t *testing.T) {
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go tool not on PATH: cannot run the tags helper")
	}
	root, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile(filepath.Join(root, "packaging", "windows", "build-installer.ps1"))
	if err != nil {
		t.Fatalf("read build-installer.ps1: %v", err)
	}
	if !strings.Contains(string(script), "./internal/assembly/cmd/tags") {
		t.Error("build-installer.ps1 does not take its tags from ./internal/assembly/cmd/tags")
	}
	for name, mods := range map[string][]module.Module{"neutral": neutral.Modules(), "clinic": clinic.Modules(), "property": property.Modules(), "construction": construction.Modules(), "swimschool": swimschool.Modules()} {
		cmd := exec.Command(goTool, "run", "./internal/assembly/cmd/tags", "-build", name)
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("tags -build %s: %v", name, err)
		}
		tags := strings.Split(string(out), ",")
		if len(tags) < 2 || tags[0] != "assembly" || tags[1] != "a_"+name {
			t.Fatalf("%s: tags %v", name, tags)
		}
		have := map[string]bool{}
		for _, tg := range tags {
			have[tg] = true
		}
		for _, m := range mods {
			if !have["m_"+m.Name] {
				t.Errorf("%s: no m_%s tag", name, m.Name)
			}
		}
	}
	if _, ok := tagsFor("SYNTH"); ok {
		t.Error("an unknown build has tags")
	}
}
