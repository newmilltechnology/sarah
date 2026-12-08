package parts

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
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

// The shop's technicians read the parts list and record stock movements;
// the property suite's maintenance tech is not one of the shop's roles.
func TestShopRoles(t *testing.T) {
	k := kittest.New(t, Spec())
	ctx := context.Background()
	p := k.Create(desk, "part", "", map[string]string{"number": "SYN-BP-1", "description": "SYNTH brake pads", "category": "Brakes", "unit": "set"})
	if _, err := k.Svc.List(ctx, k.As(tech), "part", recordkit.ListQuery{}); err != nil {
		t.Fatalf("technician reading parts: %v", err)
	}
	if err := k.Try(tech, "move", p.ID, map[string]string{"on": "2026-12-07", "kind": Received, "qty": "4"}); err != nil {
		t.Fatalf("technician receiving stock: %v", err)
	}
	k.Report(tech, "low")
	mt := authz.RoleMaintenanceTech
	if _, err := k.Svc.List(ctx, k.As(mt), "part", recordkit.ListQuery{}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("maintenance tech reading parts: %v", err)
	}
	if err := k.Try(mt, "move", p.ID, map[string]string{"on": "2026-12-07", "kind": UsedOnJob, "qty": "-1"}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("maintenance tech moving stock: %v", err)
	}
	if _, err := k.Svc.Report(ctx, k.As(mt), "value"); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("maintenance tech reading stock value: %v", err)
	}
}

// The part number and stock on hand rules see their whole scope, past
// recordkit.MaxList records: a duplicate of the newest of MaxList+1 parts
// is refused, and so is a movement only the newest of MaxList+1 movements
// leaves no stock for. The records are seeded by a service of the same
// module with its rules taken off (no guard, so no scope read on each
// write), over the same store and key, then checked by the module's own.
func TestRulesSeePastMaxList(t *testing.T) {
	ctx := context.Background()
	newID := func() string {
		id, err := ids.NewUUID()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	now := time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)
	store := recordkit.NewMemoryStore()
	key := bytes.Repeat([]byte{7}, 32)
	service := func(spec recordkit.Spec) *recordkit.Service {
		svc, err := recordkit.New(recordkit.Deps{Spec: spec, Store: store, Writer: audit.NewWriter(audit.NewMemoryStore()), FieldKey: key,
			Now: func() time.Time { return now }})
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}
	bare := Spec()
	for i := range bare.Kinds {
		bare.Kinds[i].Rule = nil
	}
	seed, svc := service(bare), service(Spec())
	tenant := newID()
	office := authz.Actor{TenantID: tenant, UserID: newID(), Role: desk, MFAVerified: true}
	shop := authz.Actor{TenantID: tenant, UserID: newID(), Role: tech, MFAVerified: true}
	create := func(s *recordkit.Service, a authz.Actor, kind, parent string, f map[string]string) (recordkit.Record, error) {
		now = now.Add(time.Millisecond)
		return s.Create(ctx, a, kind, parent, f)
	}
	part := func(n string) map[string]string {
		return map[string]string{"number": n, "description": "SYNTH part " + n, "category": "Other", "unit": "each"}
	}
	for i := 0; i <= recordkit.MaxList; i++ {
		if _, err := create(seed, office, "part", "", part(fmt.Sprintf("SYN-%04d", i))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := create(svc, office, "part", "", part(fmt.Sprintf("syn-%04d", recordkit.MaxList))); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("duplicate of part %d: %v", recordkit.MaxList+1, err)
	}
	p, err := create(svc, office, "part", "", part("SYN-OIL-5W30"))
	if err != nil {
		t.Fatal(err)
	}
	move := func(s *recordkit.Service, on, kind string, q int) error {
		_, err := create(s, shop, "move", p.ID, map[string]string{"on": on, "kind": kind, "qty": fmt.Sprint(q)})
		return err
	}
	for i := 0; i < recordkit.MaxList; i++ {
		if err := move(seed, "2026-12-01", Received, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := move(seed, "2026-12-06", UsedOnJob, -recordkit.MaxList); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		kind string
		q    int
		want error
	}{
		{UsedOnJob, -1, recordkit.ErrConflict},
		{Received, 1, nil},
		{UsedOnJob, -1, nil},
		{Sold, -1, recordkit.ErrConflict},
	} {
		if err := move(svc, "2026-12-07", c.kind, c.q); (c.want == nil && err != nil) || (c.want != nil && !kittest.Is(err, c.want)) {
			t.Fatalf("%s %d past %d movements: %v, want %v", c.kind, c.q, recordkit.MaxList+1, err, c.want)
		}
	}
}
