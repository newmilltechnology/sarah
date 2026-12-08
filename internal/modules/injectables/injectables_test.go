package injectables

import (
	"context"
	"testing"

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
