package equipment

import (
	"context"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/recordkit/kittest"
)

const tech = authz.RoleMaintenanceTech

func TestSpecValid(t *testing.T) {
	if err := Spec().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestAddMonths(t *testing.T) {
	if got := AddMonths("2026-06-15", 12); got != "2027-06-15" {
		t.Fatal(got)
	}
	if AddMonths("nope", 1) != "" {
		t.Fatal("malformed day")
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
