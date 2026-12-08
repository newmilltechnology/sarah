package vehicles

import (
	"context"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/recordkit/kittest"
)

const (
	desk = authz.RoleFrontDesk
	tech = authz.RoleTechnician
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

// TestShopRoles: the shop is the office and the auto repair suite's
// technician; the property maintenance tech is refused.
func TestShopRoles(t *testing.T) {
	k := kittest.New(t, Spec())
	ctx := context.Background()
	v := k.Create(desk, "vehicle", "", map[string]string{"owner": k.Ref("customer"), "make": "SYNTH Motors", "model": "Coupe", "unit": "km"})
	reading := map[string]string{"on": "2026-12-01", "reading": "1000", "source": "Check-in"}
	if err := k.Try(authz.RoleTechnician, "reading", v.ID, reading); err != nil {
		t.Fatalf("technician reading: %v", err)
	}
	if _, err := k.Svc.Get(ctx, k.As(authz.RoleTechnician), v.ID); err != nil {
		t.Fatalf("technician read a vehicle: %v", err)
	}
	if _, err := k.Svc.Report(ctx, k.As(authz.RoleTechnician), "due"); err != nil {
		t.Fatalf("technician report: %v", err)
	}
	if err := k.Try(authz.RoleTechnician, "vehicle", "", map[string]string{"owner": k.Ref("customer"), "make": "SYNTH Motors", "model": "Coupe", "unit": "km"}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("technician made a vehicle: %v", err)
	}
	if err := k.Try(authz.RoleMaintenanceTech, "reading", v.ID, reading); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("maintenance tech reading: %v", err)
	}
	if _, err := k.Svc.Get(ctx, k.As(authz.RoleMaintenanceTech), v.ID); err == nil {
		t.Fatal("maintenance tech read a vehicle")
	}
	if _, err := k.Svc.Report(ctx, k.As(authz.RoleMaintenanceTech), "due"); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("maintenance tech report: %v", err)
	}
}

// TestReadingCorrection: a correction is a new baseline, so a mistaken
// reading stops counting once it is corrected; readings go by date, then
// creation, a new one last on its day; and no reading, a correction
// included, is dated after today. Each case has its own vehicle.
func TestReadingCorrection(t *testing.T) {
	type step struct {
		on, reading, source string
		want                error
	}
	cases := []struct {
		name  string
		steps []step
	}{
		{"a correction is a new baseline", []step{
			{"2026-11-01", "180000", "Check-in", nil}, // a typo for 18000
			{"2026-11-02", "18000", "Correction", nil},
			{"2026-12-01", "18500", "Check-in", nil},                   // the typo no longer counts
			{"2026-12-02", "18400", "Check-in", recordkit.ErrConflict}, // below a reading after the correction
			{"2026-11-03", "17000", "Check-in", recordkit.ErrConflict}, // below the correction
			{"2026-11-03", "18000", "Check-in", nil},
		}},
		{"a back-dated reading is compared up to the next correction", []step{
			{"2026-12-01", "18500", "Check-in", nil},
			{"2026-11-02", "18000", "Correction", nil},
			{"2026-10-15", "100000", "Customer told us", nil}, // past the correction, 18500 no longer bounds it
			{"2026-11-01", "180000", "Check-in", nil},
			{"2026-10-20", "190000", "Check-in", recordkit.ErrConflict}, // above the 2026-11-01 reading
			{"2026-10-20", "150000", "Check-in", nil},
		}},
		{"readings on one day go in the order made", []step{
			{"2026-12-03", "30000", "Check-in", nil},
			{"2026-12-03", "20000", "Correction", nil},
			{"2026-12-03", "25000", "Check-out", nil}, // after the correction, so 30000 no longer counts
			{"2026-12-03", "24000", "Check-out", recordkit.ErrConflict},
			{"2026-12-04", "24000", "Check-in", recordkit.ErrConflict},
		}},
		{"no reading is dated after today", []step{
			{"2026-12-01", "1000", "Check-in", nil},
			{"2026-12-08", "900", "Correction", recordkit.ErrInvalid},
			{"2026-12-08", "2000", "Check-in", recordkit.ErrInvalid},
			{"2026-12-07", "900", "Correction", nil},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k := kittest.New(t, Spec())
			v := k.Create(desk, "vehicle", "", map[string]string{"owner": k.Ref("customer"), "make": "SYNTH Motors", "model": "Van", "unit": "km"})
			for _, s := range tc.steps {
				err := k.Try(tech, "reading", v.ID, map[string]string{"on": s.on, "reading": s.reading, "source": s.source})
				if (s.want == nil && err != nil) || (s.want != nil && !kittest.Is(err, s.want)) {
					t.Fatalf("%s %s %s: %v, want %v", s.on, s.reading, s.source, err, s.want)
				}
			}
		})
	}
}
