package kitwire

import (
	"testing"
	"testing/fstest"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/module"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/server"
)

func spec() recordkit.Spec {
	r := recordkit.Roles(authz.RoleAdmin)
	return recordkit.Spec{Module: "synthkit", Label: "SYNTH", Read: r, Write: r, Kinds: []recordkit.Kind{
		{Name: "thing", Label: "Thing", Plural: "Things", Documents: true,
			Fields: []recordkit.Field{{Key: "name", Label: "Name", Type: recordkit.Text}}}}}
}

func TestModuleShape(t *testing.T) {
	m := Module(spec(), fstest.MapFS{}, "documents")
	if m.Name != "synthkit" || len(m.Requires) != 1 || m.Data == nil || m.Migrations == nil {
		t.Fatalf("module %+v", m)
	}
	if err := m.Data(&module.Context{Deps: &server.Deps{}}); err == nil {
		t.Fatal("Data built without a database")
	}
	if ServiceName("synthkit") != "records.synthkit" || OwnerType("synthkit", "thing") != "synthkit.thing" {
		t.Fatal("names")
	}
	defer func() {
		if recover() == nil {
			t.Fatal("a malformed spec built a module")
		}
	}()
	bad := spec()
	bad.Module = "Bad"
	Module(bad, nil)
}
