package builds

import (
	"testing"

	"newmill-platform/internal/build"
)

// Every product has its assembly, named as the product, in the same order.
func TestEveryProductHasItsAssembly(t *testing.T) {
	all := All()
	if len(all) != len(build.All()) {
		t.Fatalf("%d assemblies, %d products", len(all), len(build.All()))
	}
	for i, p := range build.All() {
		b := all[i]
		if b.Name != string(p) || b.Profile() != p {
			t.Errorf("assembly %d is %q (%q), want %q", i, b.Name, b.Profile(), p)
		}
		if got, ok := Find(string(p)); !ok || got.Name != b.Name {
			t.Errorf("Find(%q)", p)
		}
	}
	if _, ok := Find("SYNTH"); ok {
		t.Error("an unknown assembly was found")
	}
	if Names("|")[:len("neutral|clinic")] != "neutral|clinic" {
		t.Error(Names("|"))
	}
}
