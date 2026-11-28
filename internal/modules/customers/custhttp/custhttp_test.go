package custhttp

import (
	"strings"
	"testing"

	"newmill-platform/internal/modules/customers/custsvc"
)

// The routes are there only when the service is; the full walk over HTTP is
// internal/server's data test and the acceptance walk.
func TestRoutesFollowServices(t *testing.T) {
	if got := Routes(Deps{}); len(got) != 0 {
		t.Fatalf("no services, %d routes", len(got))
	}
	got := Routes(Deps{Customers: &custsvc.Service{}})
	if len(got) != 5 {
		t.Fatalf("%d routes", len(got))
	}
	for _, r := range got {
		if r.Handler == nil || r.MaxBody != 0 || !strings.Contains(r.Pattern, " /v1/customers") {
			t.Errorf("route %q", r.Pattern)
		}
	}
}

// The name parts travel both ways on the wire.
func TestNamePartsJSON(t *testing.T) {
	in := CustomerJSON{LegalName: "SYNTH Ada Q Lovelace Jr", GivenName: "SYNTH Ada", MiddleName: "Q", FamilyName: "Lovelace", Suffix: "JR"}
	c, ok := customerFromJSON(in)
	if !ok || c.GivenName != "SYNTH Ada" || c.MiddleName != "Q" || c.FamilyName != "Lovelace" || c.Suffix != "JR" || !c.Synthetic {
		t.Fatalf("from JSON = %+v, %v", c, ok)
	}
	out := customerToJSON(c)
	if out.GivenName != in.GivenName || out.MiddleName != in.MiddleName || out.FamilyName != in.FamilyName || out.Suffix != in.Suffix {
		t.Fatalf("to JSON = %+v", out)
	}
}
