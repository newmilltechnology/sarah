package deadlines

import (
	"context"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/recordkit/kittest"
)

const pro = authz.RoleClinician

func TestSpecValid(t *testing.T) {
	if err := Spec().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestMattersAndDeadlines(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	client := k.Ref("customer")
	m := k.Create(authz.RoleFrontDesk, "matter", "", map[string]string{"client": client, "name": "SYNTH 2026 personal tax return", "type": "Tax return", "opened": "2026-11-01"})
	add := func(what, due string) recordkit.Record {
		return k.Create(pro, "deadline", m.ID, map[string]string{"what": what, "due": due, "type": "Filing"})
	}
	late := add("SYNTH late filing", "2026-12-01")
	add("SYNTH due soon", "2026-12-20")
	add("SYNTH far off", "2027-04-30")
	up := k.Report(pro, "upcoming")
	if len(up.Rows) != 2 || up.Rows[0][1] != "-6" || up.Rows[1][1] != "13" || up.Rows[0][6] != "not started" {
		t.Fatalf("upcoming %+v", up)
	}
	if od := k.Report(pro, "overdue"); len(od.Rows) != 1 || od.Rows[0][4] != "SYNTH late filing" {
		t.Fatalf("overdue %+v", od)
	}
	// Extending needs the original date kept, earlier than the new one.
	if _, err := k.Svc.Move(ctx, k.As(pro), late.ID, late.Version, "extended"); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("extended with no original date: %v", err)
	}
	late, err := k.Svc.Update(ctx, k.As(pro), late.ID, late.Version, map[string]string{"what": "SYNTH late filing", "due": "2027-01-15",
		"type": "Filing", "original": "2026-12-01"})
	if err != nil {
		t.Fatal(err)
	}
	late = k.Move(pro, late, "extended")
	k.Move(pro, late, "done")
	if od := k.Report(pro, "overdue"); len(od.Rows) != 0 {
		t.Fatalf("done deadline overdue %+v", od)
	}
	m = k.Move(authz.RoleAdmin, m, "closed")
	if err := k.Try(pro, "deadline", m.ID, map[string]string{"what": "SYNTH more", "due": "2027-01-01", "type": "Other"}); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("deadline on a closed matter: %v", err)
	}
	if DaysLeft("2026-12-31", "2027-01-01") != 1 {
		t.Fatal("days left across a year")
	}
	if _, err := k.Svc.List(ctx, k.As(authz.RoleMaintenanceTech), "matter", recordkit.ListQuery{}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("field role read matters: %v", err)
	}
}
