package videovisits

import (
	"testing"

	"newmill-platform/internal/phiguard"
)

func TestRegisterFields(t *testing.T) {
	RegisterFields()
	RegisterFields()
	names := FieldNames()
	if len(names) != 20 {
		t.Fatalf("%d names, want 20", len(names))
	}
	for _, n := range names {
		c, ok := phiguard.ClassOf(n)
		if !ok {
			t.Errorf("%s not registered", n)
			continue
		}
		want := phiguard.P1
		if n == "videovisits.join_token.hash" {
			want = phiguard.P3
		}
		if c != want {
			t.Errorf("%s is %v, want %v", n, c, want)
		}
	}
	names[0] = "changed"
	if FieldNames()[0] != "videovisits.visit.id" {
		t.Error("FieldNames is not a fresh slice")
	}
}

func TestManifest(t *testing.T) {
	m := Manifest()
	if m.Name != "videovisits" || m.Version != "0.1.0" || m.Owner != "New Mill Technology" {
		t.Fatalf("identity: %q %q %q", m.Name, m.Version, m.Owner)
	}
	names := FieldNames()
	if len(m.Fields) != len(names) {
		t.Fatalf("%d manifest fields, %d names", len(m.Fields), len(names))
	}
	RegisterFields()
	for i, f := range m.Fields {
		if f.Name != names[i] || f.Class != phiguard.MustClass(f.Name) {
			t.Errorf("field %d: %s %v", i, f.Name, f.Class)
		}
	}
	if len(m.Events) != 8 || len(m.OutsideServices) != 1 {
		t.Fatalf("events %d, outside services %d", len(m.Events), len(m.OutsideServices))
	}
	m.Fields[0].Name, m.Events[0], m.OutsideServices[0] = "x", "x", "x"
	n := Manifest()
	if n.Fields[0].Name == "x" || n.Events[0] == "x" || n.OutsideServices[0] == "x" {
		t.Fatal("Manifest slices are shared")
	}
}
