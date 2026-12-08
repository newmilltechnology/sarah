package equipment

import (
	"context"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/recordkit/kittest"
)

const tech = authz.RoleTechnician

func TestSpecValid(t *testing.T) {
	if err := Spec().Validate(); err != nil {
		t.Fatal(err)
	}
}

// A month on from the end of a month is the end of the next one, never a
// day of the month after it.
func TestAddMonths(t *testing.T) {
	for _, c := range []struct {
		day  string
		n    int
		want string
	}{
		{"2026-06-15", 12, "2027-06-15"},
		{"2026-01-31", 1, "2026-02-28"},
		{"2028-01-31", 1, "2028-02-29"},
		{"2028-02-29", 12, "2029-02-28"},
		{"2026-08-31", 6, "2027-02-28"},
		{"2026-03-31", 1, "2026-04-30"},
		{"2026-12-31", 2, "2027-02-28"},
		{"2026-10-30", 4, "2027-02-28"},
		{"2026-11-30", 1, "2026-12-30"},
		{"2026-01-31", 0, "2026-01-31"},
		{"2026-03-31", -1, "2026-02-28"},
	} {
		if got := AddMonths(c.day, c.n); got != c.want {
			t.Errorf("AddMonths(%s, %d) = %s, want %s", c.day, c.n, got, c.want)
		}
	}
	if AddMonths("nope", 1) != "" {
		t.Fatal("malformed day")
	}
}

func svc(on, next string) recordkit.Record {
	return recordkit.Record{Fields: map[string]string{"on": on, "next": next}}
}

// Among the services on the latest date, a next date set on any of them is
// used (the largest if several); the interval only counts when none has one.
func TestNextDueSameDay(t *testing.T) {
	unit := func(every string) recordkit.Record {
		return recordkit.Record{Fields: map[string]string{"installed": "2025-12-01", "every": every}}
	}
	for _, c := range []struct {
		name      string
		every     string
		services  []recordkit.Record
		due, last string
	}{
		{"no next, then next", "", []recordkit.Record{svc("2026-12-01", ""), svc("2026-12-01", "2027-12-01")}, "2027-12-01", "2026-12-01"},
		{"next, then no next", "", []recordkit.Record{svc("2026-12-01", "2027-12-01"), svc("2026-12-01", "")}, "2027-12-01", "2026-12-01"},
		{"next beats the interval", "12", []recordkit.Record{svc("2026-12-01", ""), svc("2026-12-01", "2027-03-01")}, "2027-03-01", "2026-12-01"},
		{"largest next", "", []recordkit.Record{svc("2026-12-01", "2027-06-01"), svc("2026-12-01", "2027-12-01"), svc("2026-12-01", "2027-03-01")}, "2027-12-01", "2026-12-01"},
		{"earlier date's next ignored", "", []recordkit.Record{svc("2026-11-01", "2027-11-01"), svc("2026-12-01", "")}, "", "2026-12-01"},
		{"earlier date's next ignored, interval", "6", []recordkit.Record{svc("2026-12-01", ""), svc("2026-11-01", "2027-11-01")}, "2027-06-01", "2026-12-01"},
		{"interval from the latest", "1", []recordkit.Record{svc("2026-10-31", "")}, "2026-11-30", "2026-10-31"},
		{"interval from the install", "12", nil, "2026-12-01", ""},
		{"nothing says", "", nil, "", ""},
	} {
		if due, last := NextDue(unit(c.every), c.services); due != c.due || last != c.last {
			t.Errorf("%s: NextDue = %q, %q; want %q, %q", c.name, due, last, c.due, c.last)
		}
	}
}

func TestUnitsAndService(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	cust := k.Ref("customer")
	unit := func(typ, installed, warranty, every string) recordkit.Record {
		return k.Create(authz.RoleFrontDesk, "unit", "", map[string]string{"customer": cust, "type": typ, "make": "SYNTH",
			"installed": installed, "warranty": warranty, "every": every})
	}
	furnace := unit("Furnace", "2025-12-20", "2027-01-31", "12") // due 2026-12-20 from the install
	heater := unit("Water heater", "2020-03-01", "2026-03-01", "")
	pump := unit("Heat pump", "2024-05-01", "", "6")
	if err := k.Try(tech, "service", pump.ID, map[string]string{"on": "2026-10-01", "type": "Maintenance", "work": "SYNTH filters"}); err != nil {
		t.Fatal(err)
	}
	// Overdue by its own next date.
	if err := k.Try(tech, "service", heater.ID, map[string]string{"on": "2026-06-01", "type": "Inspection", "work": "SYNTH anode check", "next": "2026-12-01"}); err != nil {
		t.Fatal(err)
	}
	r := k.Report(tech, "due")
	if len(r.Rows) != 2 || r.Rows[0][0] != "2026-12-01" || r.Rows[0][1] != "overdue" || r.Rows[1][0] != "2026-12-20" || r.Rows[1][2] != recordkit.RefCell("customer", cust) {
		t.Fatalf("due %+v", r)
	}
	if w := k.Report(tech, "warranty"); len(w.Rows) != 1 || w.Rows[0][0] != "2027-01-31" {
		t.Fatalf("warranty %+v", w)
	}
	if err := k.Try(tech, "service", furnace.ID, map[string]string{"on": "2025-12-01", "type": "Repair", "work": "SYNTH before install"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("service before the install: %v", err)
	}
	if err := k.Try(tech, "service", furnace.ID, map[string]string{"on": "2026-12-07", "type": "Maintenance", "work": "SYNTH", "next": "2026-12-07"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("next service on the same day: %v", err)
	}
	if err := k.Try(authz.RoleFrontDesk, "unit", "", map[string]string{"customer": cust, "type": "Boiler", "installed": "2026-01-01", "warranty": "2025-01-01"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("warranty before install: %v", err)
	}
	k.Move(authz.RoleAdmin, heater, "removed")
	if r := k.Report(tech, "due"); len(r.Rows) != 1 {
		t.Fatalf("removed unit still due %+v", r)
	}
	if _, err := k.Svc.List(ctx, k.As(authz.RoleClinician), "unit", recordkit.ListQuery{}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("clinical role read units: %v", err)
	}
}

// fitsTable fails the test when a stored row breaks the kit table's check
// day_end IS NULL OR (day IS NOT NULL AND day_end >= day), which the
// memory store does not enforce and PostgreSQL does.
func fitsTable(k *kittest.Kit, id string) recordkit.Row {
	k.T.Helper()
	row, err := k.Store.Get(context.Background(), k.As(authz.RoleAdmin).TenantID, id)
	if err != nil {
		k.T.Fatal(err)
	}
	if row.DayEnd != "" && (row.Day == "" || row.DayEnd < row.Day) {
		k.T.Fatalf("row day %q day_end %q breaks the table's check", row.Day, row.DayEnd)
	}
	return row
}

// A unit already at a customer's site can carry a warranty end with no
// install date; the warranty is kept sealed, not in the day_end column, and
// the warranty report and rule still read it.
func TestWarrantyWithoutInstall(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	cust := k.Ref("customer")
	if u, _ := Spec().Kind("unit"); u.EndField != "" || u.DayField != "installed" {
		t.Fatalf("unit kind day %q end %q", u.DayField, u.EndField)
	}
	u := k.Create(authz.RoleFrontDesk, "unit", "", map[string]string{"customer": cust, "type": "Furnace", "make": "SYNTH", "warranty": "2027-01-15"})
	if row := fitsTable(k, u.ID); row.Day != "" || row.DayEnd != "" {
		t.Fatalf("stored day %q day_end %q", row.Day, row.DayEnd)
	}
	if u.Fields["warranty"] != "2027-01-15" || u.Fields["installed"] != "" {
		t.Fatalf("created %+v", u.Fields)
	}
	d, err := k.Svc.Get(ctx, k.As(tech), u.ID)
	if err != nil || d.Record.Fields["warranty"] != "2027-01-15" {
		t.Fatalf("read back %+v %v", d.Record.Fields, err)
	}
	if w := k.Report(tech, "warranty"); len(w.Rows) != 1 || w.Rows[0][0] != "2027-01-15" || w.Rows[0][5] != "" {
		t.Fatalf("warranty %+v", w)
	}
	// Setting the install later keeps the rule: not on or after the warranty end.
	k.Tick()
	if _, err := k.Svc.Update(ctx, k.As(authz.RoleFrontDesk), u.ID, u.Version, map[string]string{"customer": cust, "type": "Furnace", "make": "SYNTH",
		"warranty": "2027-01-15", "installed": "2027-01-15"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("install on the warranty end: %v", err)
	}
	k.Tick()
	u2, err := k.Svc.Update(ctx, k.As(authz.RoleFrontDesk), u.ID, u.Version, map[string]string{"customer": cust, "type": "Furnace", "make": "SYNTH",
		"warranty": "2027-01-15", "installed": "2024-01-15"})
	if err != nil || u2.Fields["warranty"] != "2027-01-15" || u2.Fields["installed"] != "2024-01-15" {
		t.Fatalf("set install %+v %v", u2.Fields, err)
	}
	if row := fitsTable(k, u.ID); row.Day != "2024-01-15" || row.DayEnd != "" {
		t.Fatalf("stored day %q day_end %q", row.Day, row.DayEnd)
	}
	// Clearing the install again leaves the warranty alone.
	k.Tick()
	u3, err := k.Svc.Update(ctx, k.As(authz.RoleFrontDesk), u.ID, u2.Version, map[string]string{"customer": cust, "type": "Furnace", "make": "SYNTH",
		"warranty": "2027-01-15"})
	if err != nil || u3.Fields["warranty"] != "2027-01-15" || u3.Fields["installed"] != "" {
		t.Fatalf("clear install %+v %v", u3.Fields, err)
	}
	fitsTable(k, u.ID)
	if err := k.Try(authz.RoleFrontDesk, "unit", "", map[string]string{"customer": cust, "type": "Boiler", "installed": "2026-01-01", "warranty": "2026-01-01"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("warranty on the install day: %v", err)
	}
}

// Same-day services in the due report: the Maintenance with a next date
// counts though a Repair with none was logged first that day.
func TestDueSameDayServices(t *testing.T) {
	k := kittest.New(t, Spec())
	cust := k.Ref("customer")
	u := k.Create(authz.RoleFrontDesk, "unit", "", map[string]string{"customer": cust, "type": "Boiler", "make": "SYNTH", "installed": "2020-01-01"})
	if err := k.Try(tech, "service", u.ID, map[string]string{"on": "2026-12-01", "type": "Repair", "work": "SYNTH valve"}); err != nil {
		t.Fatal(err)
	}
	if err := k.Try(tech, "service", u.ID, map[string]string{"on": "2026-12-01", "type": "Maintenance", "work": "SYNTH tune", "next": "2026-12-20"}); err != nil {
		t.Fatal(err)
	}
	if r := k.Report(tech, "due"); len(r.Rows) != 1 || r.Rows[0][0] != "2026-12-20" || r.Rows[0][7] != "2026-12-01" || r.IDs[0] != u.ID {
		t.Fatalf("due %+v", r)
	}
}

// The trades technician reads and writes the equipment register, a unit and
// its customer included; the property maintenance tech has nothing here.
func TestCrewRoles(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	cust := k.Ref("customer")
	u := k.Create(tech, "unit", "", map[string]string{"customer": cust, "type": "Heat pump", "make": "SYNTH", "installed": "2026-11-01"})
	if err := k.Try(tech, "service", u.ID, map[string]string{"on": "2026-11-01", "type": "Installation", "work": "SYNTH install"}); err != nil {
		t.Fatalf("technician service: %v", err)
	}
	if _, err := k.Svc.List(ctx, k.As(tech), "unit", recordkit.ListQuery{}); err != nil {
		t.Fatalf("technician list: %v", err)
	}
	k.Report(tech, "due")
	k.Report(tech, "warranty")
	mt := authz.RoleMaintenanceTech
	if err := k.Try(mt, "unit", "", map[string]string{"customer": cust, "type": "Boiler", "make": "SYNTH"}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("maintenance tech created a unit: %v", err)
	}
	if err := k.Try(mt, "service", u.ID, map[string]string{"on": "2026-12-01", "type": "Repair", "work": "SYNTH"}); err == nil {
		t.Fatal("maintenance tech logged a service")
	}
	if _, err := k.Svc.List(ctx, k.As(mt), "unit", recordkit.ListQuery{}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("maintenance tech read units: %v", err)
	}
	if _, err := k.Svc.Get(ctx, k.As(mt), u.ID); err == nil {
		t.Fatal("maintenance tech read a unit")
	}
	if _, err := k.Svc.Report(ctx, k.As(mt), "due"); err == nil {
		t.Fatal("maintenance tech read the due report")
	}
}
