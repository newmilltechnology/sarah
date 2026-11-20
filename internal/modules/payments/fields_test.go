package payments

import (
	"reflect"
	"strings"
	"testing"

	"newmill-platform/internal/phiguard"
)

func TestRegisterFieldsClasses(t *testing.T) {
	RegisterFields()
	RegisterFields() // idempotent
	names := FieldNames()
	if len(names) != len(chargeFields)+len(paymentFields)+len(settingsFields) {
		t.Fatalf("FieldNames has %d names", len(names))
	}
	for _, n := range names {
		c, ok := phiguard.ClassOf(n)
		want := phiguard.P1
		if strings.HasPrefix(n, settingsPrefix) {
			want = phiguard.P0
		}
		if !ok || c != want {
			t.Errorf("%s: class %v, registered %v; want %v", n, c, ok, want)
		}
	}
}

// snake turns a Go field name into its registered snake_case form.
func snake(s string) string {
	s = strings.ReplaceAll(s, "ID", "Id")
	var b strings.Builder
	for i, r := range s {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('_')
			}
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

func TestFieldTablesMatchStructs(t *testing.T) {
	for _, tc := range []struct {
		typ    reflect.Type
		fields []string
	}{
		{reflect.TypeOf(Charge{}), chargeFields},
		{reflect.TypeOf(Payment{}), paymentFields},
		{reflect.TypeOf(Config{}), settingsFields},
	} {
		if tc.typ.NumField() != len(tc.fields) {
			t.Errorf("%s has %d fields, table has %d", tc.typ, tc.typ.NumField(), len(tc.fields))
			continue
		}
		for i := 0; i < tc.typ.NumField(); i++ {
			if got := snake(tc.typ.Field(i).Name); got != tc.fields[i] {
				t.Errorf("%s field %d: %s, table %s", tc.typ, i, got, tc.fields[i])
			}
		}
	}
}

func TestManifest(t *testing.T) {
	m := Manifest()
	if m.Name != "payments" || m.Version == "" || m.Owner != "New Mill Technology" {
		t.Errorf("identity %+v", m)
	}
	names := FieldNames()
	if len(m.Fields) != len(names) {
		t.Fatalf("manifest has %d fields, FieldNames %d", len(m.Fields), len(names))
	}
	for i, f := range m.Fields {
		if f.Name != names[i] {
			t.Errorf("field %d: %s vs %s", i, f.Name, names[i])
		}
	}
	if len(m.Events) != 5 || len(m.Listens) != 3 || len(m.OutsideServices) != 1 {
		t.Errorf("events %v listens %v outside %v", m.Events, m.Listens, m.OutsideServices)
	}
	m.Events[0] = "SYNTH"
	if Manifest().Events[0] != EventChargeCreated {
		t.Error("Manifest returned a shared slice")
	}
}
