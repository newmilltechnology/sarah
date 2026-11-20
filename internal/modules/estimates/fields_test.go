package estimates

import (
	"strings"
	"testing"

	"newmill-platform/internal/phiguard"
)

func TestFieldClasses(t *testing.T) {
	RegisterFields()
	RegisterFields() // idempotent
	names := FieldNames()
	if len(names) != len(fieldTable) {
		t.Fatalf("FieldNames has %d, table %d", len(names), len(fieldTable))
	}
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			t.Errorf("duplicate field %s", n)
		}
		seen[n] = true
		if !strings.HasPrefix(n, "estimates.") {
			t.Errorf("%s lacks the module prefix", n)
		}
		c, ok := phiguard.ClassOf(n)
		if !ok {
			t.Errorf("%s not registered", n)
			continue
		}
		want := phiguard.P1
		switch {
		case strings.HasSuffix(n, ".diagnoses") || strings.HasSuffix(n, ".diag_pointers") || strings.HasSuffix(n, ".doc_html"):
			want = phiguard.P2
		case n == "estimates.billing_identity.tin":
			want = phiguard.P1
		case strings.HasPrefix(n, "estimates.fee."), strings.HasPrefix(n, "estimates.billing_identity."), strings.HasPrefix(n, "estimates.clinician_billing."):
			want = phiguard.P0
		}
		if c != want {
			t.Errorf("%s is %v, want %v", n, c, want)
		}
	}
	for _, must := range []string{"estimates.gfe.client_name", "estimates.gfe.diagnoses", "estimates.superbill_line.paid_cents", "estimates.self_pay.self_pay", "estimates.billing_identity.tin"} {
		if !seen[must] {
			t.Errorf("%s missing", must)
		}
	}
	names[0] = "changed"
	if FieldNames()[0] == "changed" {
		t.Error("FieldNames shares its slice")
	}
}

func TestManifest(t *testing.T) {
	m := Manifest()
	if m.Name != "estimates" || m.Version == "" || m.Owner == "" {
		t.Errorf("identity %+v", m)
	}
	names := FieldNames()
	if len(m.Fields) != len(names) {
		t.Fatalf("manifest has %d fields", len(m.Fields))
	}
	for i, f := range m.Fields {
		if f.Name != names[i] || f.Class != phiguard.MustClass(f.Name) {
			t.Errorf("field %d: %+v", i, f)
		}
	}
	if strings.Join(m.Events, ",") != "gfe.issued,gfe.superseded,superbill.issued" {
		t.Errorf("events %v", m.Events)
	}
	if strings.Join(m.Listens, ",") != "appointment.booked,appointment.changed" {
		t.Errorf("listens %v", m.Listens)
	}
	if len(m.OutsideServices) != 0 {
		t.Errorf("outside services %v", m.OutsideServices)
	}
}
