package kennels

import (
	"context"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/recordkit/kittest"
)

const attendant = authz.RoleAttendant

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

// stayIn books a stay for pet in run as the front desk and returns the
// error.
func stayIn(k *kittest.Kit, run, owner, pet, arrive, leave string) error {
	return k.Try(authz.RoleFrontDesk, "stay", run, map[string]string{"owner": owner, "pet": pet, "species": "Dog", "arrive": arrive, "leave": leave})
}

func TestDaycareGroupTakesManyPets(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	owner := k.Ref("customer")
	daycare := k.Create(authz.RoleAdmin, "run", "", map[string]string{"name": "SYNTH Daycare", "type": "Daycare group", "size": "Any"})
	for _, pet := range []string{"SYNTH Juniper", "SYNTH Pip", "SYNTH Otis"} {
		if err := stayIn(k, daycare.ID, owner, pet, "2026-12-07", "2026-12-07"); err != nil {
			t.Fatalf("daycare day for %s: %v", pet, err)
		}
	}
	run := k.Create(authz.RoleAdmin, "run", "", map[string]string{"name": "SYNTH Run 2", "type": "Kennel run", "size": "Large"})
	if err := stayIn(k, run.ID, owner, "SYNTH Rex", "2026-12-07", "2026-12-10"); err != nil {
		t.Fatal(err)
	}
	if err := stayIn(k, run.ID, owner, "SYNTH Bo", "2026-12-09", "2026-12-11"); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("two boarding stays share a night in a kennel run: %v", err)
	}
	if err := stayIn(k, run.ID, owner, "SYNTH Bo", "2026-12-07", "2026-12-07"); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("daycare day in a kennel run already held: %v", err)
	}

	// A daycare group holding two pets on a day stays a daycare group.
	f := map[string]string{}
	for key, v := range daycare.Fields {
		f[key] = v
	}
	f["type"] = "Kennel run"
	if _, err := k.Svc.Update(ctx, k.As(authz.RoleAdmin), daycare.ID, daycare.Version, f); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("daycare group made a kennel run while holding three pets a day: %v", err)
	}
	f["notes"] = "SYNTH outdoor yard"
	f["type"] = "Daycare group"
	daycare, err := k.Svc.Update(ctx, k.As(authz.RoleAdmin), daycare.ID, daycare.Version, f)
	if err != nil {
		t.Fatalf("daycare group's notes: %v", err)
	}
	stays, err := k.Svc.List(ctx, k.As(authz.RoleFrontDesk), "stay", recordkit.ListQuery{ParentID: daycare.ID})
	if err != nil || len(stays) != 3 {
		t.Fatalf("daycare stays %d: %v", len(stays), err)
	}
	k.Move(authz.RoleFrontDesk, stays[0], "cancelled")
	k.Move(authz.RoleFrontDesk, stays[1], "no_show")
	f["type"] = "Kennel run"
	if _, err := k.Svc.Update(ctx, k.As(authz.RoleAdmin), daycare.ID, daycare.Version, f); err != nil {
		t.Fatalf("daycare group made a kennel run holding one pet: %v", err)
	}
}

func TestAttendantKeepsCareLog(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	run := k.Create(authz.RoleAdmin, "run", "", map[string]string{"name": "SYNTH Run 3", "type": "Suite"})
	stay := k.Create(authz.RoleFrontDesk, "stay", run.ID, map[string]string{"owner": k.Ref("customer"), "pet": "SYNTH Mabel", "species": "Cat",
		"arrive": "2026-12-07", "leave": "2026-12-09", "vaccines": "yes"})
	stay = k.Move(authz.RoleFrontDesk, stay, "checked_in")
	if err := k.Try(authz.RoleAttendant, "care", stay.ID, map[string]string{"on": "2026-12-07", "time": "07:30", "what": Fed, "note": "SYNTH half cup"}); err != nil {
		t.Fatalf("attendant care entry: %v", err)
	}
	if l, err := k.Svc.List(ctx, k.As(authz.RoleAttendant), "care", recordkit.ListQuery{ParentID: stay.ID}); err != nil || len(l) != 1 {
		t.Fatalf("attendant care log %d: %v", len(l), err)
	}
	if err := k.Try(authz.RoleMaintenanceTech, "care", stay.ID, map[string]string{"on": "2026-12-07", "what": Walk}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("maintenance tech care entry: %v", err)
	}
	if _, err := k.Svc.List(ctx, k.As(authz.RoleMaintenanceTech), "run", recordkit.ListQuery{}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("maintenance tech read runs: %v", err)
	}
}
