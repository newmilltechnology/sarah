package credentials

import (
	"context"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/recordkit/kittest"
)

func TestSpecValid(t *testing.T) {
	if err := Spec().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestState(t *testing.T) {
	for exp, want := range map[string]string{"": "no expiry", "2026-12-06": "expired", "2026-12-07": "expires today",
		"2026-12-08": "expires tomorrow", "2027-01-06": "expires in 30 days", "2027-06-01": "current"} {
		if got := State("2026-12-07", exp); got != want {
			t.Errorf("State(%q) = %q, want %q", exp, got, want)
		}
	}
}

func TestRegister(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	add := func(person, typ, issued, expires string) recordkit.Record {
		return k.Create(authz.RoleAdmin, "credential", "", map[string]string{"person": person, "type": typ, "issued": issued, "expires": expires})
	}
	add("SYNTH Casey Field", "CPR and first aid", "2024-12-01", "2026-12-01")
	add("SYNTH Casey Field", "Background check", "2025-01-10", "")
	add("SYNTH Ari Moss", "TB test", "2026-01-15", "2027-01-15")
	old := add("SYNTH Ari Moss", "Driver's licence", "2021-05-01", "2026-05-01")
	k.Move(authz.RoleAdmin, old, "archived")
	r := k.Report(authz.RoleFrontDesk, "expiring")
	if len(r.Rows) != 2 || r.Rows[0][1] != "expired" || r.Rows[1][1] != "expires in 39 days" {
		t.Fatalf("expiring %+v", r)
	}
	if g := k.Report(authz.RoleAdmin, "register"); len(g.Rows) != 3 || g.Rows[0][0] != "SYNTH Ari Moss" || g.Note != "3 credentials for 2 staff." {
		t.Fatalf("register %+v", g)
	}
	if err := k.Try(authz.RoleAdmin, "credential", "", map[string]string{"person": "SYNTH X", "type": "Other", "issued": "2026-01-01", "expires": "2025-01-01"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("expires before issued: %v", err)
	}
	if err := k.Try(authz.RoleFrontDesk, "credential", "", map[string]string{"person": "SYNTH X", "type": "Other"}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("front desk wrote a credential: %v", err)
	}
	if _, err := k.Svc.List(ctx, k.As(authz.RoleClinician), "credential", recordkit.ListQuery{}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("clinician read the register: %v", err)
	}
}
