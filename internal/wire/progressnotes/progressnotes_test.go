package progressnotes

import "testing"

func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != "progressnotes" || len(m.Requires) != 2 || m.Requires[0] != "customers" || m.Requires[1] != "scheduling" ||
		m.Migrations == nil || m.Settings == nil {
		t.Fatalf("progressnotes module %+v", m)
	}
	if m.Data != nil || m.Jobs != nil || m.Start != nil {
		t.Fatal("progressnotes has no hooks")
	}
}
