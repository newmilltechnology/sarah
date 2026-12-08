package conflicts

import (
	"context"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/recordkit/kittest"
)

const lawyer = authz.RoleClinician

func TestSpecValid(t *testing.T) {
	if err := Spec().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestMatch(t *testing.T) {
	for _, c := range []struct{ a, b, want string }{
		{"SYNTH Acme Ltd.", "synth acme ltd", Exact},
		{"SYNTH Smith", "SYNTH John Smith", Partial},
		{"SYNTH John Smith", "Smith, SYNTH John", Partial},
		{"SYNTH Jones", "SYNTH John Smith", ""},
		{"J", "SYNTH J Smith", ""},
		{"", "SYNTH", ""},
	} {
		if got := Match(c.a, c.b); got != c.want {
			t.Errorf("Match(%q, %q) = %q, want %q", c.a, c.b, got, c.want)
		}
	}
}

// TestMatchInitials: single letters are dropped before the partial
// comparison, so an initial in either name, in either order, does not hide
// a match, and unrelated names still do not match.
func TestMatchInitials(t *testing.T) {
	for _, c := range []struct{ a, b, want string }{
		{"SYNTH John Smith", "SYNTH J Smith", Partial},
		{"SYNTH J Smith", "SYNTH John Smith", Partial},
		{"J R Smith", "John Smith", Partial},
		{"John Smith", "J R Smith", Partial},
		{"SYNTH J. R. Smith", "SYNTH John Smith", Partial},
		{"SYNTH John Smith", "SYNTH J. R. Smith", Partial},
		{"SYNTH J Smith", "SYNTH J Smith", Exact},
		{"SYNTH J Smith", "SYNTH Jane Jones", ""},
		{"SYNTH John Smith", "SYNTH J Jones", ""},
		{"SYNTH J Jones", "SYNTH John Smith", ""},
		{"J R", "SYNTH John Smith", ""},
		{"SYNTH John Smith", "J R", ""},
		// A repeated word counts once, so the order of the names never
		// decides the result.
		{"SYNTH Mohamed Ali", "SYNTH Mohamed Mohamed", Partial},
		{"SYNTH Mohamed Mohamed", "SYNTH Mohamed Ali", Partial},
		{"SYNTH Lee Lee", "SYNTH Kim Park", ""},
	} {
		if got := Match(c.a, c.b); got != c.want {
			t.Errorf("Match(%q, %q) = %q, want %q", c.a, c.b, got, c.want)
		}
	}
}

// TestChecksInitials: a party recorded with an initial is reported when an
// open check searches the full name, and the other way round.
func TestChecksInitials(t *testing.T) {
	k := kittest.New(t, Spec())
	k.Create(authz.RoleFrontDesk, "party", "", map[string]string{"name": "SYNTH J. Smith", "role": "Opposing party"})
	k.Create(authz.RoleFrontDesk, "party", "", map[string]string{"name": "SYNTH Robin Avery", "role": "Former client"})
	k.Create(authz.RoleFrontDesk, "check", "", map[string]string{"on": "2026-12-07", "matter": "SYNTH lease dispute",
		"names": "SYNTH John Smith\nSYNTH R. T. Avery\nSYNTH Dana Rowe"})
	r := k.Report(lawyer, "matches")
	if len(r.Rows) != 2 {
		t.Fatalf("matches %+v", r)
	}
	got := map[string]string{}
	for _, row := range r.Rows {
		got[row[2]] = row[3] + "|" + row[5]
	}
	if got["SYNTH John Smith"] != "SYNTH J. Smith|"+Partial || got["SYNTH R. T. Avery"] != "SYNTH Robin Avery|"+Partial {
		t.Fatalf("matches %+v", r)
	}
}

func TestChecks(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	k.Create(authz.RoleFrontDesk, "party", "", map[string]string{"name": "SYNTH Northwind Holdings", "role": "Opposing party",
		"aliases": "SYNTH Northwind Ltd\nSYNTH NW Trading", "matter": "SYNTH v. Northwind"})
	k.Create(authz.RoleFrontDesk, "party", "", map[string]string{"name": "SYNTH Avery Quill", "role": "Former client"})
	c := k.Create(authz.RoleFrontDesk, "check", "", map[string]string{"on": "2026-12-07", "matter": "SYNTH purchase of a shop",
		"names": "SYNTH Dana Rowe\nSYNTH NW Trading\nSYNTH Quill"})
	r := k.Report(lawyer, "matches")
	if len(r.Rows) != 2 || r.Rows[0][4] != "SYNTH NW Trading" || r.Rows[0][5] != Exact || r.Rows[1][3] != "SYNTH Avery Quill" || r.Rows[1][5] != Partial {
		t.Fatalf("matches %+v", r)
	}
	if err := k.Try(lawyer, "check", "", map[string]string{"on": "2026-12-08", "matter": "SYNTH later", "names": "SYNTH X"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("check dated tomorrow: %v", err)
	}
	c = k.Move(lawyer, c, "conflict")
	if _, err := k.Svc.Move(ctx, k.As(lawyer), c.ID, c.Version, "waived"); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("waived with no waiver: %v", err)
	}
	f := map[string]string{}
	for key, v := range c.Fields {
		f[key] = v
	}
	f["waiver"] = "SYNTH both clients consented in writing, 2026-12-07."
	c, err := k.Svc.Update(ctx, k.As(lawyer), c.ID, c.Version, f)
	if err != nil {
		t.Fatal(err)
	}
	c = k.Move(lawyer, c, "waived")
	f["decision"] = "SYNTH changed after the decision"
	if _, err := k.Svc.Update(ctx, k.As(lawyer), c.ID, c.Version, f); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("edit a waived check: %v", err)
	}
	if r := k.Report(lawyer, "matches"); len(r.Rows) != 0 {
		t.Fatalf("decided check still listed %+v", r)
	}
	if _, err := k.Svc.List(ctx, k.As(authz.RoleMaintenanceTech), "party", recordkit.ListQuery{}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("field role read parties: %v", err)
	}
}
