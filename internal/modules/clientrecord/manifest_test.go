package clientrecord

import (
	"reflect"
	"testing"

	"newmill-platform/internal/modules/clientrecord/clientapi"
	"newmill-platform/internal/phiguard"
)

func TestManifestIdentity(t *testing.T) {
	m := Manifest()
	if m.Name != "client_record" {
		t.Errorf("Manifest().Name = %q, want %q", m.Name, "client_record")
	}
	if m.Version != "0.1.0" {
		t.Errorf("Manifest().Version = %q, want %q", m.Version, "0.1.0")
	}
	if m.Owner != "New Mill Technology" {
		t.Errorf("Manifest().Owner = %q, want %q", m.Owner, "New Mill Technology")
	}
}

func TestManifestFieldsMatchClientStructFields(t *testing.T) {
	m := Manifest()
	names := make([]string, 0, len(m.Fields))
	for _, f := range m.Fields {
		names = append(names, f.Name)
	}
	if want := clientStructFieldNames(); !reflect.DeepEqual(names, want) {
		t.Errorf("Manifest() fields = %q, want every exported field of Client, %q", names, want)
	}
}

func TestManifestFieldsMatchFieldNames(t *testing.T) {
	m := Manifest()
	names := make([]string, 0, len(m.Fields))
	for _, f := range m.Fields {
		names = append(names, f.Name)
	}
	if want := FieldNames(); !reflect.DeepEqual(names, want) {
		t.Errorf("Manifest() fields = %q, want FieldNames() %q", names, want)
	}
}

func TestManifestFieldClassesMatchRegistry(t *testing.T) {
	RegisterFields()
	for _, f := range Manifest().Fields {
		registered, ok := phiguard.ClassOf(f.Name)
		if !ok {
			t.Errorf("Manifest() lists %q but RegisterFields never registered it", f.Name)
			continue
		}
		if registered != f.Class {
			t.Errorf("Manifest() class for %q = %v, but the registry holds %v", f.Name, f.Class, registered)
		}
	}
}

func TestManifestP1FieldsAreExactlyTheNonP0List(t *testing.T) {
	p0 := make(map[string]bool, len(wantP0Names))
	for _, name := range wantP0Names {
		p0[name] = true
	}
	var gotP1, wantP1 []string
	for _, f := range Manifest().Fields {
		if f.Class == phiguard.P1 {
			gotP1 = append(gotP1, f.Name)
		}
	}
	for _, name := range wantFieldNames {
		if !p0[name] {
			wantP1 = append(wantP1, name)
		}
	}
	if !reflect.DeepEqual(gotP1, wantP1) {
		t.Errorf("Manifest() P1 fields = %q, want %q", gotP1, wantP1)
	}
	for _, name := range wantP0Names {
		for _, f := range Manifest().Fields {
			if f.Name == name && f.Class != phiguard.P0 {
				t.Errorf("Manifest() class for %q = %v, want %v", name, f.Class, phiguard.P0)
			}
		}
	}
}

func TestManifestEvents(t *testing.T) {
	want := []string{
		"client.created",
		"client.updated",
		clientapi.EventClientDischarged,
		clientapi.EventClientArchived,
		clientapi.EventClientReactivated,
	}
	got := Manifest().Events
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Manifest().Events = %q, want %q", got, want)
	}
}

func TestManifestHasNoOutsideServices(t *testing.T) {
	if got := Manifest().OutsideServices; len(got) != 0 {
		t.Errorf("Manifest().OutsideServices = %q, want none", got)
	}
}

func TestManifestReturnsACopy(t *testing.T) {
	first := Manifest()
	if len(first.Fields) == 0 || len(first.Events) == 0 {
		t.Fatalf("Manifest() returned empty slices: fields %q, events %q", first.Fields, first.Events)
	}
	first.Fields[0].Name = "SYNTH-overwritten"
	first.Fields[0].Class = phiguard.P3
	first.Events[0] = "SYNTH-overwritten"
	first.OutsideServices = append(first.OutsideServices, "SYNTH-service")

	second := Manifest()
	if second.Fields[0].Name == "SYNTH-overwritten" || second.Fields[0].Class == phiguard.P3 {
		t.Errorf("Manifest() shares its Fields slice with the caller: got %+v", second.Fields[0])
	}
	if second.Events[0] == "SYNTH-overwritten" {
		t.Errorf("Manifest() shares its Events slice with the caller: got %q", second.Events)
	}
	if len(second.OutsideServices) != 0 {
		t.Errorf("Manifest() shares its OutsideServices slice with the caller: got %q", second.OutsideServices)
	}
}
