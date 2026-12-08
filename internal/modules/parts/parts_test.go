package parts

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

func TestPartsStockAndReports(t *testing.T) {
	k := kittest.New(t, Spec())
	filter := map[string]string{"number": "SYN-OF-100", "description": "SYNTH oil filter", "category": "Filters", "unit": "each",
		"cost": "4.10", "price": "9.95", "reorder_at": "5", "reorder_qty": "20", "supplier": "SYNTH Supply", "bin": "A1"}
	p := k.Create(desk, "part", "", filter)
	filter["number"] = "syn-of-100"
	if err := k.Try(desk, "part", "", filter); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("duplicate part number: %v", err)
	}
	if err := k.Try(tech, "part", "", map[string]string{"number": "SYN-X", "description": "SYNTH", "category": "Other", "unit": "each"}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("tech made a part: %v", err)
	}
	mv := func(kind, q string) error {
		return k.Try(tech, "move", p.ID, map[string]string{"on": "2026-12-07", "kind": kind, "qty": q})
	}
	for _, c := range []struct {
		kind, q string
		want    error
	}{
		{Received, "-3", recordkit.ErrInvalid},
		{UsedOnJob, "2", recordkit.ErrInvalid},
		{Correction, "0", recordkit.ErrInvalid},
		{Received, "8", nil},
		{UsedOnJob, "-9", recordkit.ErrConflict},
		{UsedOnJob, "-4", nil},
		{Correction, "-1", nil},
	} {
		if err := mv(c.kind, c.q); (c.want == nil && err != nil) || (c.want != nil && !kittest.Is(err, c.want)) {
			t.Fatalf("%s %s: %v, want %v", c.kind, c.q, err, c.want)
		}
	}
	if err := k.Try(tech, "move", p.ID, map[string]string{"on": "2026-12-08", "kind": Received, "qty": "1"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("movement tomorrow: %v", err)
	}
	low := k.Report(desk, "low")
	if len(low.Rows) != 1 || low.Rows[0][4] != "3" || low.Rows[0][6] != "20" {
		t.Fatalf("low %+v", low)
	}
	val := k.Report(desk, "value")
	if len(val.Rows) != 2 || val.Rows[1][1] != "3" || val.Rows[1][2] != "12.30" || val.Rows[1][3] != "29.85" {
		t.Fatalf("value %+v", val)
	}
	k.Move(desk, p, "discontinued")
	if err := mv(Received, "5"); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("received on a discontinued part: %v", err)
	}
	if err := mv(Sold, "-3"); err != nil {
		t.Fatalf("selling off a discontinued part: %v", err)
	}
	if low := k.Report(desk, "low"); len(low.Rows) != 0 {
		t.Fatal("discontinued part listed to reorder")
	}
}
