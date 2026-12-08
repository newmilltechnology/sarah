package kennels

import (
	"context"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/recordkit/kittest"
)

const attendant = authz.RoleMaintenanceTech

func TestSpecValid(t *testing.T) {
	if err := Spec().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestOverlap(t *testing.T) {
	s := func(a, l string) recordkit.Record {
		return recordkit.Record{Fields: map[string]string{"arrive": a, "leave": l}}
	}
	for _, c := range []struct {
		a, b recordkit.Record
		want bool
	}{
		{s("2026-12-07", "2026-12-10"), s("2026-12-10", "2026-12-12"), false}, // out the morning the next arrives
		{s("2026-12-07", "2026-12-10"), s("2026-12-09", "2026-12-12"), true},
		{s("2026-12-07", "2026-12-07"), s("2026-12-07", "2026-12-07"), true}, // two daycare days
		{s("2026-12-07", "2026-12-07"), s("2026-12-08", "2026-12-09"), false},
		{s("2026-12-05", "2026-12-08"), s("2026-12-07", "2026-12-07"), true},
	} {
		if got := Overlap(c.a, c.b); got != c.want {
			t.Errorf("Overlap(%v, %v) = %v", c.a.Fields, c.b.Fields, got)
		}
	}
}

func TestBoarding(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	run := k.Create(authz.RoleAdmin, "run", "", map[string]string{"name": "SYNTH Run 1", "type": "Kennel run", "size": "Large"})
	if err := k.Try(authz.RoleAdmin, "run", "", map[string]string{"name": "synth run 1", "type": "Suite"}); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("run name twice: %v", err)
	}
	owner := k.Ref("customer")
	stay := func(pet, arrive, leave string) (recordkit.Record, error) {
		f := map[string]string{"owner": owner, "pet": pet, "species": "Dog", "arrive": arrive, "leave": leave, "medication": "SYNTH half tablet at 08:00"}
		if err := k.Try(authz.RoleFrontDesk, "stay", run.ID, f); err != nil {
			return recordkit.Record{}, err
		}
		l, err := k.Svc.List(ctx, k.As(authz.RoleFrontDesk), "stay", recordkit.ListQuery{ParentID: run.ID})
		if err != nil {
			return recordkit.Record{}, err
		}
		for _, r := range l {
			if r.Fields["pet"] == pet {
				return r, nil
			}
		}
		t.Fatal("stay not listed")
		return recordkit.Record{}, nil
	}
	rex, err := stay("SYNTH Rex", "2026-12-07", "2026-12-10")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stay("SYNTH Bo", "2026-12-09", "2026-12-11"); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("double booked run: %v", err)
	}
	if _, err := stay("SYNTH Bo", "2026-12-10", "2026-12-12"); err != nil {
		t.Fatalf("arrive the day the last leaves: %v", err)
	}
	if b := k.Report(attendant, "today"); len(b.Rows) != 1 || b.Rows[0][0] != "arriving" || b.Rows[0][7] != "yes" {
		t.Fatalf("today %+v", b)
	}
	if a := k.Report(attendant, "arrivals"); len(a.Rows) != 2 || a.Rows[1][3] != "SYNTH Bo" {
		t.Fatalf("arrivals %+v", a)
	}
	if err := k.Try(attendant, "care", rex.ID, map[string]string{"on": "2026-12-07", "what": Fed}); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("care before check-in: %v", err)
	}
	if _, err := k.Svc.Move(ctx, k.As(authz.RoleFrontDesk), rex.ID, rex.Version, "checked_in"); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("checked in with no vaccinations seen: %v", err)
	}
	f := map[string]string{}
	for key, v := range rex.Fields {
		f[key] = v
	}
	f["vaccines"] = "yes"
	rex, err = k.Svc.Update(ctx, k.As(authz.RoleFrontDesk), rex.ID, rex.Version, f)
	if err != nil {
		t.Fatal(err)
	}
	rex = k.Move(authz.RoleFrontDesk, rex, "checked_in")
	if err := k.Try(attendant, "care", rex.ID, map[string]string{"on": "2026-12-07", "time": "08:05", "what": Medication}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("medication with no note: %v", err)
	}
	if err := k.Try(attendant, "care", rex.ID, map[string]string{"on": "2026-12-07", "time": "25:00", "what": Fed}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("bad clock time: %v", err)
	}
	if err := k.Try(attendant, "care", rex.ID, map[string]string{"on": "2026-12-07", "time": "08:05", "what": Medication, "note": "SYNTH half tablet"}); err != nil {
		t.Fatal(err)
	}
	if b := k.Report(attendant, "today"); len(b.Rows) != 1 || b.Rows[0][0] != "in" {
		t.Fatalf("today after check-in %+v", b)
	}
	k.Move(authz.RoleAdmin, run, "closed")
	if _, err := stay("SYNTH Max", "2026-12-20", "2026-12-21"); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("booked in a closed run: %v", err)
	}
	if _, err := k.Svc.List(ctx, k.As(authz.RoleVendor), "run", recordkit.ListQuery{}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("vendor read runs: %v", err)
	}
}
