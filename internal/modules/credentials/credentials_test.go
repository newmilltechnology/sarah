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

// A credential may have an expiry and no issue date: it is saved, shows on
// the expiring view and the register, and keeps no end date in the
// table's day_end column (whose CHECK needs a day). Clearing the issue
// date of a dated credential keeps its expiry; expires still follows
// issued when both are set.
func TestExpiryWithoutIssueDate(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	admin := k.As(authz.RoleAdmin)
	tb := k.Create(authz.RoleAdmin, "credential", "", map[string]string{"person": "SYNTH Dana Reed", "type": "TB test", "expires": "2027-01-15"})
	if tb.Fields["expires"] != "2027-01-15" || tb.Fields["issued"] != "" {
		t.Fatalf("saved %+v", tb.Fields)
	}
	row, err := k.Store.Get(ctx, admin.TenantID, tb.ID)
	if err != nil || row.Day != "" || row.DayEnd != "" {
		t.Fatalf("stored row day %q day_end %q: %v", row.Day, row.DayEnd, err)
	}
	if d, err := k.Svc.Get(ctx, admin, tb.ID); err != nil || d.Record.Fields["expires"] != "2027-01-15" {
		t.Fatalf("read back %+v: %v", d.Record.Fields, err)
	}
	r := k.Report(authz.RoleFrontDesk, "expiring")
	if len(r.Rows) != 1 || r.IDs[0] != tb.ID || r.Rows[0][0] != "2027-01-15" || r.Rows[0][1] != "expires in 39 days" || r.Rows[0][2] != "SYNTH Dana Reed" {
		t.Fatalf("expiring %+v", r)
	}
	if g := k.Report(authz.RoleAdmin, "register"); len(g.Rows) != 1 || g.Rows[0][2] != "" || g.Rows[0][3] != "2027-01-15" || g.Rows[0][4] != "expires in 39 days" {
		t.Fatalf("register %+v", g)
	}

	cpr := k.Create(authz.RoleAdmin, "credential", "", map[string]string{"person": "SYNTH Lee Hart", "type": "CPR and first aid", "issued": "2025-12-01", "expires": "2026-12-20"})
	if row, err := k.Store.Get(ctx, admin.TenantID, cpr.ID); err != nil || row.Day != "2025-12-01" || row.DayEnd != "" {
		t.Fatalf("stored row day %q day_end %q: %v", row.Day, row.DayEnd, err)
	}
	k.Tick()
	cleared, err := k.Svc.Update(ctx, admin, cpr.ID, cpr.Version, map[string]string{"person": "SYNTH Lee Hart", "type": "CPR and first aid", "expires": "2026-12-20"})
	if err != nil || cleared.Fields["issued"] != "" || cleared.Fields["expires"] != "2026-12-20" {
		t.Fatalf("clear issued %+v: %v", cleared.Fields, err)
	}
	for _, f := range []map[string]string{
		{"person": "SYNTH Lee Hart", "type": "CPR and first aid", "issued": "2026-01-10", "expires": "2026-01-09"},
		{"person": "SYNTH Lee Hart", "type": "CPR and first aid", "issued": "2026-01-10", "expires": "2026-01-10"},
		{"person": "SYNTH Lee Hart", "type": "CPR and first aid", "issued": "2026-12-08", "expires": "2027-12-08"},
	} {
		k.Tick()
		if _, err := k.Svc.Update(ctx, admin, cleared.ID, cleared.Version, f); !kittest.Is(err, recordkit.ErrInvalid) {
			t.Fatalf("update %v: %v", f, err)
		}
	}
	if r := k.Report(authz.RoleAdmin, "expiring"); len(r.Rows) != 2 || r.IDs[0] != cpr.ID || r.IDs[1] != tb.ID {
		t.Fatalf("expiring after edits %+v", r)
	}
}
