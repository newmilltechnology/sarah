package inspections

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

func TestInspectionItemsAndFollowUp(t *testing.T) {
	k := kittest.New(t, Spec())
	car := k.Ref(VehicleRef)
	if err := k.Try(tech, "inspection", "", map[string]string{"vehicle": car, "on": "2026-12-08", "form": "Courtesy check"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("inspection tomorrow: %v", err)
	}
	if err := k.Try(tech, "inspection", "", map[string]string{"vehicle": k.ID(), "on": "2026-12-07", "form": "Courtesy check"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("unknown vehicle: %v", err)
	}
	in := k.Create(tech, "inspection", "", map[string]string{"vehicle": car, "on": "2026-12-07", "form": "Full inspection", "odometer": "82000"})
	item := func(name, rating, rec, est, dec string) error {
		return k.Try(tech, "item", in.ID, map[string]string{"area": "Brakes", "name": name, "rating": rating, "recommend": rec, "estimate": est, "decision": dec})
	}
	if err := item("SYNTH front pads", Attention, "", "", ""); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("attention with no recommendation: %v", err)
	}
	if err := item("SYNTH rotors", Good, "", "", "Approved"); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("decision with nothing recommended: %v", err)
	}
	for _, c := range [][5]string{
		{"SYNTH front pads", Attention, "Replace front pads", "189.95", "Declined"},
		{"SYNTH wiper blades", Watch, "Replace wipers", "39.50", "Deferred"},
		{"SYNTH battery", Attention, "Replace battery", "210", "Approved"},
		{"SYNTH tires", Good, "", "", ""},
	} {
		if err := item(c[0], c[1], c[2], c[3], c[4]); err != nil {
			t.Fatalf("item %s: %v", c[0], err)
		}
	}
	open := k.Report(desk, "open")
	if len(open.Rows) != 1 || open.Rows[0][4] != "1" || open.Rows[0][5] != "1" || open.Rows[0][6] != "2" || open.Rows[0][1] != recordkit.RefCell(VehicleRef, car) {
		t.Fatalf("open %+v", open)
	}
	fu := k.Report(desk, "followup")
	if len(fu.Rows) != 2 || fu.Note != "2 items, 229.45 estimated in all." {
		t.Fatalf("follow up %+v", fu)
	}
	in = k.Move(tech, in, "ready")
	in = k.Move(desk, in, "reviewed")
	k.Move(desk, in, "closed")
	if err := item("SYNTH late item", Good, "", "", ""); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("item on a closed inspection: %v", err)
	}
	if open := k.Report(desk, "open"); len(open.Rows) != 0 {
		t.Fatal("closed inspection still open")
	}
	if _, err := k.Svc.Report(context.Background(), k.As(authz.RoleClinician), "open"); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("clinician report: %v", err)
	}
}

// TestShopRoles: auto repair's technician works inspections; a role the
// shop does not name, the property suite's maintenance tech or vendor,
// is refused everywhere (a record it may not read is not found).
func TestShopRoles(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	car := k.Ref(VehicleRef)
	in := k.Create(tech, "inspection", "", map[string]string{"vehicle": car, "on": "2026-12-07", "form": "Courtesy check"})
	it := k.Create(tech, "item", in.ID, map[string]string{"area": "Tires and wheels", "name": "SYNTH left front tire", "rating": Good})
	it, err := k.Svc.Update(ctx, k.As(tech), it.ID, it.Version, map[string]string{"area": "Tires and wheels", "name": "SYNTH left front tire",
		"rating": Watch, "measure": "4/32 in", "note": "SYNTH worn on the outer edge", "recommend": "Rotate and align"})
	if err != nil || it.Fields["measure"] != "4/32 in" {
		t.Fatalf("technician records an item: %+v %v", it, err)
	}
	if err := k.Svc.OwnerMayWrite("item")(ctx, k.As(tech), it.ID); err != nil {
		t.Fatalf("technician attaches a photo: %v", err)
	}
	k.Report(tech, "open")
	for _, r := range []authz.Role{authz.RoleVendor, authz.RoleMaintenanceTech, authz.Role("synth_unknown")} {
		if err := k.Try(r, "inspection", "", map[string]string{"vehicle": car, "on": "2026-12-07", "form": "Courtesy check"}); !kittest.Is(err, recordkit.ErrForbidden) {
			t.Fatalf("%s creates an inspection: %v", r, err)
		}
		if err := k.Try(r, "item", in.ID, map[string]string{"area": "Brakes", "name": "SYNTH pads", "rating": Good}); !kittest.Is(err, recordkit.ErrForbidden) {
			t.Fatalf("%s records an item: %v", r, err)
		}
		if _, err := k.Svc.Update(ctx, k.As(r), it.ID, it.Version, map[string]string{"area": "Tires and wheels", "name": "SYNTH left front tire",
			"rating": Good}); !kittest.Is(err, recordkit.ErrNotFound) {
			t.Fatalf("%s changes an item: %v", r, err)
		}
		if err := k.Svc.OwnerMayWrite("item")(ctx, k.As(r), it.ID); !kittest.Is(err, recordkit.ErrNotFound) {
			t.Fatalf("%s attaches a photo: %v", r, err)
		}
		if _, err := k.Svc.Report(ctx, k.As(r), "open"); !kittest.Is(err, recordkit.ErrForbidden) {
			t.Fatalf("%s report: %v", r, err)
		}
	}
}
