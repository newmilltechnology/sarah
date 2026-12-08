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

// A reference names the module it points into, and a module that does not
// require it is refused.
func TestRefModules(t *testing.T) {
	s := spec()
	s.Kinds[0].Fields = append(s.Kinds[0].Fields, recordkit.Field{Key: "owner", Label: "Owner", Type: recordkit.Ref, RefType: "customer"})
	s.Kinds = append(s.Kinds, recordkit.Kind{Name: "part", Label: "Part", Plural: "Parts", Parent: "thing",
		Fields: []recordkit.Field{{Key: "car", Label: "Car", Type: recordkit.Ref, RefType: "synthcars.car"}}},
		recordkit.Kind{Name: "note", Label: "Note", Plural: "Notes", Parent: "thing",
			Fields: []recordkit.Field{{Key: "of", Label: "Of", Type: recordkit.Ref, RefType: "synthkit.thing"}}})
	if got := RefModules(s); len(got) != 2 || got[0] != "customers" || got[1] != "synthcars" {
		t.Fatalf("RefModules = %v", got)
	}
	if m := Module(s, fstest.MapFS{}, "documents", "customers", "synthcars"); len(m.Requires) != 3 {
		t.Fatalf("requires %v", m.Requires)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("a module referring to customers without requiring it was built")
		}
	}()
	Module(s, fstest.MapFS{}, "documents", "synthcars")
}
