package injectables

import (
	"context"
	"testing"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/recordkit/kittest"
)

const injector = authz.RoleClinician

func TestSpecValid(t *testing.T) {
	if err := Spec().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestLotsAndUses(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	p := k.Create(injector, "product", "", map[string]string{"name": "SYNTH toxin A", "type": "Neurotoxin", "unit": "units"})
	lot := func(n, received, expires, qty string) recordkit.Record {
		return k.Create(injector, "lot", p.ID, map[string]string{"number": n, "received": received, "expires": expires, "qty": qty})
	}
	a := lot("SYNTH-L1", "2026-10-01", "2027-01-15", "100")
	b := lot("SYNTH-L2", "2026-11-01", "2027-06-30", "50")
	if err := k.Try(injector, "lot", p.ID, map[string]string{"number": "synth-l1", "received": "2026-11-02", "expires": "2027-02-01", "qty": "10"}); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("lot number twice: %v", err)
	}
	if err := k.Try(injector, "lot", p.ID, map[string]string{"number": "SYNTH-L3", "received": "2026-11-02", "expires": "2026-11-01", "qty": "10"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("expiry before receipt: %v", err)
	}
	c1, c2 := k.Ref("customer"), k.Ref("customer")
	use := func(l recordkit.Record, kind, qty, client string) error {
		return k.Try(injector, "use", l.ID, map[string]string{"on": "2026-12-07", "kind": kind, "qty": qty, "client": client, "area": "SYNTH glabella"})
	}
	if err := use(a, Administered, "20", c1); err != nil {
		t.Fatal(err)
	}
	if err := use(a, Administered, "20", ""); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("administered to no one: %v", err)
	}
	if err := use(a, Wasted, "-5", ""); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("negative waste: %v", err)
	}
	if err := use(a, Administered, "81", c2); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("more than the lot holds: %v", err)
	}
	if err := use(b, Administered, "10", c2); err != nil {
		t.Fatal(err)
	}
	if r := k.Report(injector, "expiring"); len(r.Rows) != 1 || r.Rows[0][2] != "SYNTH-L1" || r.Rows[0][3] != "80 units" {
		t.Fatalf("expiring %+v", r)
	}
	if r := k.Report(injector, "stock"); len(r.Rows) != 1 || r.Rows[0][2] != "2" || r.Rows[0][3] != "120 units" || r.Rows[0][4] != "2027-01-15" {
		t.Fatalf("stock %+v", r)
	}
	b = k.Move(injector, b, "quarantined")
	if err := use(b, Administered, "5", c1); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("given from a quarantined lot: %v", err)
	}
	k.Move(authz.RoleAdmin, b, "recalled")
	r := k.Report(injector, "recall")
	if len(r.Rows) != 1 || r.Rows[0][1] != "SYNTH-L2" || r.Rows[0][4] != recordkit.RefCell("customer", c2) || r.Rows[0][6] != "10 units" {
		t.Fatalf("recall %+v", r)
	}
	if err := use(b, Returned, "40", ""); err != nil {
		t.Fatalf("return a recalled lot: %v", err)
	}
	if _, err := k.Svc.List(ctx, k.As(authz.RoleFrontDesk), "lot", recordkit.ListQuery{ParentID: p.ID}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("front desk read lots: %v", err)
	}
}

func TestExpiredLot(t *testing.T) {
	k := kittest.New(t, Spec())
	p := k.Create(injector, "product", "", map[string]string{"name": "SYNTH filler B", "type": "Dermal filler", "unit": "syringes"})
	l := k.Create(injector, "lot", p.ID, map[string]string{"number": "SYNTH-OLD", "received": "2026-01-01", "expires": "2026-12-01", "qty": "4"})
	if err := k.Try(injector, "use", l.ID, map[string]string{"on": "2026-12-07", "kind": Administered, "qty": "1", "client": k.Ref("customer")}); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("given after expiry: %v", err)
	}
	if r := k.Report(injector, "expiring"); len(r.Rows) != 1 || r.Rows[0][5] != "expired: do not use" {
		t.Fatalf("expired lot %+v", r)
	}
	if err := k.Try(injector, "use", l.ID, map[string]string{"on": "2026-12-07", "kind": Wasted, "qty": "4"}); err != nil {
		t.Fatalf("discard an expired lot's stock: %v", err)
	}
}

// A lot's quantity received is fixed once saved: a recount is a Count
// correction use, so an edit cannot take the balance below its uses.
func TestLotQtyFixed(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	p := k.Create(injector, "product", "", map[string]string{"name": "SYNTH toxin C", "type": "Neurotoxin", "unit": "units"})
	l := k.Create(injector, "lot", p.ID, map[string]string{"number": "SYNTH-L1", "received": "2026-10-01", "expires": "2027-06-30", "qty": "100"})
	if err := k.Try(injector, "use", l.ID, map[string]string{"on": "2026-12-07", "kind": Administered, "qty": "80", "client": k.Ref("customer")}); err != nil {
		t.Fatal(err)
	}
	edit := func(qty, notes string) (recordkit.Record, error) {
		k.Tick()
		return k.Svc.Update(ctx, k.As(injector), l.ID, l.Version, map[string]string{"number": "SYNTH-L1", "received": "2026-10-01",
			"expires": "2027-06-30", "qty": qty, "notes": notes})
	}
	for _, qty := range []string{"50", "150"} {
		if _, err := edit(qty, ""); !kittest.Is(err, recordkit.ErrConflict) {
			t.Fatalf("qty changed to %s: %v", qty, err)
		}
	}
	l2, err := edit("100", "SYNTH kept in the second fridge")
	if err != nil || l2.Version != 2 {
		t.Fatalf("edit keeping the qty: %+v %v", l2, err)
	}
	if r := k.Report(injector, "stock"); len(r.Rows) != 1 || r.Rows[0][3] != "20 units" {
		t.Fatalf("stock %+v", r)
	}
}

// A recalled lot stays recalled: its stock leaves by a use, and its
// clients stay on the recall trace.
func TestRecalledIsFinal(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	p := k.Create(injector, "product", "", map[string]string{"name": "SYNTH filler D", "type": "Dermal filler", "unit": "syringes"})
	l := k.Create(injector, "lot", p.ID, map[string]string{"number": "SYNTH-L9", "received": "2026-11-01", "expires": "2027-06-30", "qty": "10"})
	c := k.Ref("customer")
	if err := k.Try(injector, "use", l.ID, map[string]string{"on": "2026-12-01", "kind": Administered, "qty": "3", "client": c, "area": "SYNTH lips"}); err != nil {
		t.Fatal(err)
	}
	l = k.Move(injector, l, "quarantined")
	l = k.Move(authz.RoleAdmin, l, "recalled")
	if err := k.Try(injector, "use", l.ID, map[string]string{"on": "2026-12-07", "kind": Wasted, "qty": "7", "note": "SYNTH destroyed on recall"}); err != nil {
		t.Fatalf("waste a recalled lot's stock: %v", err)
	}
	for _, to := range []string{"discarded", "available", "quarantined", "used_up"} {
		if _, err := k.Svc.Move(ctx, k.As(authz.RoleAdmin), l.ID, l.Version, to); !kittest.Is(err, recordkit.ErrConflict) {
			t.Fatalf("recalled moved to %s: %v", to, err)
		}
	}
	if lk, _ := Spec().Kind("lot"); len(lk.Moves["recalled"]) != 0 {
		t.Fatalf("moves out of recalled: %v", lk.Moves["recalled"])
	}
	r := k.Report(injector, "recall")
	if len(r.Rows) != 1 || r.Rows[0][1] != "SYNTH-L9" || r.Rows[0][2] != "recalled" || r.Rows[0][4] != recordkit.RefCell("customer", c) {
		t.Fatalf("recall %+v", r)
	}
}

// The balance is kept in date order: a dose back-dated before a count-over
// correction is refused when the lot could not have held it that day.
func TestBalanceInDateOrder(t *testing.T) {
	k := kittest.New(t, Spec())
	p := k.Create(injector, "product", "", map[string]string{"name": "SYNTH toxin E", "type": "Neurotoxin", "unit": "units"})
	l := k.Create(injector, "lot", p.ID, map[string]string{"number": "SYNTH-L5", "received": "2026-11-20", "expires": "2027-06-30", "qty": "10"})
	c := k.Ref("customer")
	use := func(on, kind, qty, client string) error {
		return k.Try(injector, "use", l.ID, map[string]string{"on": on, "kind": kind, "qty": qty, "client": client})
	}
	if err := use("2026-12-06", Correction, "5", ""); err != nil {
		t.Fatal(err)
	}
	if err := use("2026-12-02", Administered, "12", c); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("dose back-dated before the count over: %v", err)
	}
	if err := use("2026-12-03", Correction, "-11", ""); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("count short back-dated below zero: %v", err)
	}
	if err := use("2026-12-07", Administered, "12", c); err != nil {
		t.Fatalf("dose after the count over: %v", err)
	}
	if err := use("2026-12-03", Wasted, "2", ""); err != nil {
		t.Fatalf("waste the lot held: %v", err)
	}
	if r := k.Report(injector, "stock"); len(r.Rows) != 1 || r.Rows[0][3] != "1 units" {
		t.Fatalf("stock %+v", r)
	}
}

// balanceHolds runs the balance in date order, then creation, and judges a
// use only from its own day on: a shortfall on an earlier day, which the
// use does not change, does not refuse it.
func TestBalanceHolds(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	rec := func(id, on, kind, qty string, made int) recordkit.Record {
		return recordkit.Record{ID: id, Kind: "use", Fields: map[string]string{"on": on, "kind": kind, "qty": qty},
			CreatedAt: t0.Add(time.Duration(made) * time.Minute)}
	}
	lot := recordkit.Record{ID: "SYNTH-lot", Kind: "lot", Fields: map[string]string{"qty": "5"}}
	// 5, then -3 on 12-02 (made before this rule), then 7 on 12-04.
	uses := []recordkit.Record{
		rec("SYNTH-u2", "2026-12-04", Correction, "10", 2),
		rec("SYNTH-u1", "2026-12-02", Administered, "8", 1),
	}
	for _, c := range []struct {
		name string
		next recordkit.Record
		want bool
	}{
		{"after the shortfall and the recount", rec("SYNTH-n1", "2026-12-05", Wasted, "7", 3), true},
		{"past what the recount left", rec("SYNTH-n2", "2026-12-05", Wasted, "8", 3), false},
		{"before the shortfall", rec("SYNTH-n3", "2026-12-01", Wasted, "1", 3), false},
		{"recount before the shortfall that covers it", rec("SYNTH-n4", "2026-12-01", Correction, "3", 3), true},
		{"same day as the recount, made later", rec("SYNTH-n5", "2026-12-04", Wasted, "7", 3), true},
		{"same day as the shortfall, made later", rec("SYNTH-n6", "2026-12-02", Wasted, "1", 3), false},
	} {
		if got := balanceHolds(lot, uses, c.next); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if uses[0].ID != "SYNTH-u2" {
		t.Fatal("balanceHolds reordered the caller's uses")
	}
}
