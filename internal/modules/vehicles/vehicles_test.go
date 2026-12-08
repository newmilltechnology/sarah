package vehicles

import (
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/recordkit/kittest"
)

const (
	desk = authz.RoleFrontDesk
	tech = authz.RoleMaintenanceTech
)

func TestSpecValid(t *testing.T) {
	if err := Spec().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestVehiclesReadingsAndDue(t *testing.T) {
	k := kittest.New(t, Spec())
	owner := k.Ref("customer")
	car := map[string]string{"owner": owner, "year": "2019", "make": "SYNTH Motors", "model": "Wagon", "plate": "SYN 123",
		"vin": "1SYNTH0000ABC0001", "unit": "km"}
	v := k.Create(desk, "vehicle", "", car)
	if Name(v) != "2019 SYNTH Motors Wagon (SYN 123)" {
		t.Fatalf("name %q", Name(v))
	}
	if err := k.Try(tech, "vehicle", "", car); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("tech made a vehicle: %v", err)
	}
	if err := k.Try(desk, "vehicle", "", car); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("second vehicle with one VIN: %v", err)
	}
	car["vin"] = "1synth0000abc0002"
	if err := k.Try(desk, "vehicle", "", car); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("lower-case VIN: %v", err)
	}
	car["vin"] = "1SYNTHO000ABC0002"
	if err := k.Try(desk, "vehicle", "", car); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("VIN with an O: %v", err)
	}
	read := func(on, v2, src string) error {
		return k.Try(tech, "reading", v.ID, map[string]string{"on": on, "reading": v2, "source": src})
	}
	if err := read("2026-11-01", "80000", "Check-in"); err != nil {
		t.Fatal(err)
	}
	if err := read("2026-12-01", "79000", "Check-in"); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("odometer went back: %v", err)
	}
	if err := read("2026-10-01", "81000", "Customer told us"); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("earlier reading higher: %v", err)
	}
	if err := read("2026-12-01", "79000", "Correction"); err != nil {
		t.Fatalf("correction refused: %v", err)
	}
	if err := read("2026-12-08", "90000", "Check-in"); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("reading tomorrow: %v", err)
	}
	if err := read("2026-12-05", "82000", "Check-out"); err != nil {
		t.Fatal(err)
	}
	if err := k.Try(desk, "due", v.ID, map[string]string{"what": "SYNTH oil change"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("due with no date or odometer: %v", err)
	}
	k.Create(desk, "due", v.ID, map[string]string{"what": "SYNTH oil change", "due_on": "2026-12-20", "due_at": "85000"})
	k.Create(desk, "due", v.ID, map[string]string{"what": "SYNTH timing belt", "due_on": "2027-06-01"})
	k.Create(desk, "due", v.ID, map[string]string{"what": "SYNTH brake fluid", "due_on": "2026-11-30"})
	tab := k.Report(tech, "due")
	if len(tab.Rows) != 2 || tab.Rows[0][0] != "2026-11-30 (past)" || tab.Rows[1][4] != "85000 km" || tab.Rows[0][2] != recordkit.RefCell("customer", owner) {
		t.Fatalf("due report %+v", tab)
	}
	k.Move(desk, v, "gone")
	if tab := k.Report(desk, "due"); len(tab.Rows) != 0 {
		t.Fatal("a vehicle that is gone still shows services due")
	}
	if err := k.Try(authz.RoleVendor, "reading", v.ID, map[string]string{"on": "2026-12-06", "reading": "83000", "source": "Check-in"}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("vendor: %v", err)
	}
}
