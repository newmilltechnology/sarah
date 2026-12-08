package druglog

import (
	"context"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/recordkit/kittest"
)

const vet = authz.RoleClinician

func TestSpecValid(t *testing.T) {
	if err := Spec().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestDrugLog(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	d := k.Create(authz.RoleAdmin, "drug", "", map[string]string{"name": "SYNTH sedative", "strength": "100 mg/mL", "schedule": "Schedule III", "unit": "mL"})
	c := k.Create(authz.RoleAdmin, "container", d.ID, map[string]string{"number": "SYNTH-B1", "received": "2026-11-01", "expires": "2027-11-01", "amount": "10"})
	if err := k.Try(authz.RoleAdmin, "container", d.ID, map[string]string{"number": "synth-b1", "received": "2026-11-02", "expires": "2027-11-02", "amount": "10"}); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("container number twice: %v", err)
	}
	owner := k.Ref("customer")
	entry := func(f map[string]string) error {
		if f["on"] == "" {
			f["on"] = "2026-12-07"
		}
		if f["by"] == "" {
			f["by"] = "SYNTH Dr Vale"
		}
		k.Tick()
		return k.Try(vet, "entry", c.ID, f)
	}
	if err := entry(map[string]string{"kind": Administered, "amount": "0.35", "patient": "SYNTH Rex", "owner": owner, "time": "09:10"}); err != nil {
		t.Fatal(err)
	}
	if err := entry(map[string]string{"kind": Administered, "amount": "0.5"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("dose for no patient: %v", err)
	}
	if err := entry(map[string]string{"kind": Wasted, "amount": "0.15", "time": "09:12"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("waste with no witness: %v", err)
	}
	if err := entry(map[string]string{"kind": Wasted, "amount": "0.15", "witness": "synth dr vale "}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("witnessed by the same person: %v", err)
	}
	if err := entry(map[string]string{"kind": Wasted, "amount": "0.15", "witness": "SYNTH Tech Rowe", "time": "09:12", "reason": "SYNTH drawn up, not used"}); err != nil {
		t.Fatal(err)
	}
	if err := entry(map[string]string{"kind": Dispensed, "amount": "9.51", "patient": "SYNTH Bo", "owner": owner}); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("more than is left: %v", err)
	}
	if err := entry(map[string]string{"kind": Over, "amount": "0.05", "witness": "SYNTH Tech Rowe", "time": "17:00"}); err != nil {
		t.Fatal(err)
	}
	b := k.Report(vet, "balances")
	if len(b.Rows) != 1 || b.Rows[0][6] != "9.55 mL" || b.Rows[0][7] != "2026-12-07" {
		t.Fatalf("balances %+v", b)
	}
	l := k.Report(vet, "log")
	if len(l.Rows) != 4 || l.Rows[0][4] != "Received" || l.Rows[1][10] != "9.65" || l.Rows[1][7] != recordkit.RefCell("customer", owner) ||
		l.Rows[2][10] != "9.50" || l.Rows[3][10] != "9.55" {
		t.Fatalf("running log %+v", l)
	}
	if w := k.Report(vet, "witnessed"); len(w.Rows) != 2 || w.Rows[0][6] != "SYNTH Tech Rowe" {
		t.Fatalf("witnessed %+v", w)
	}
	c = k.Move(vet, c, "quarantined")
	if err := entry(map[string]string{"kind": Administered, "amount": "0.1", "patient": "SYNTH Rex", "owner": owner}); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("dose from a quarantined container: %v", err)
	}
	if err := entry(map[string]string{"kind": Disposed, "amount": "9.55", "witness": "SYNTH Tech Rowe", "reason": "SYNTH damaged seal"}); err != nil {
		t.Fatal(err)
	}
	k.Move(authz.RoleAdmin, c, "disposed")
	if len(k.Report(vet, "balances").Rows) != 0 {
		t.Fatal("disposed container still listed")
	}
	if _, err := k.Svc.List(ctx, k.As(authz.RoleFrontDesk), "drug", recordkit.ListQuery{}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("front desk read the drug log: %v", err)
	}
}

func TestExpiredContainer(t *testing.T) {
	k := kittest.New(t, Spec())
	d := k.Create(vet, "drug", "", map[string]string{"name": "SYNTH analgesic", "schedule": "Schedule IV", "unit": "tablets"})
	c := k.Create(vet, "container", d.ID, map[string]string{"number": "SYNTH-T1", "received": "2025-01-01", "expires": "2026-12-01", "amount": "30"})
	if err := k.Try(vet, "entry", c.ID, map[string]string{"on": "2026-12-07", "kind": Dispensed, "amount": "10", "patient": "SYNTH Mia", "owner": k.Ref("customer"), "by": "SYNTH Dr Vale"}); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("dispensed after expiry: %v", err)
	}
	if b := k.Report(vet, "balances"); len(b.Rows) != 1 || b.Rows[0][3] != "in use, expired" {
		t.Fatalf("expired container %+v", b)
	}
}
