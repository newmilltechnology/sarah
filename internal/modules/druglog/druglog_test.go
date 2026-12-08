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
	// With no time it sorts before the day's 09:10 dose and 09:12 waste,
	// so the log would go below zero after them.
	if err := entry(map[string]string{"kind": Disposed, "amount": "9.55", "witness": "SYNTH Tech Rowe", "reason": "SYNTH damaged seal"}); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("untimed disposal before the day's entries: %v", err)
	}
	if err := entry(map[string]string{"kind": Disposed, "amount": "9.55", "witness": "SYNTH Tech Rowe", "time": "17:30", "reason": "SYNTH damaged seal"}); err != nil {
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

// withField is fields with key set to v, the rest copied.
func withField(fields map[string]string, key, v string) map[string]string {
	out := map[string]string{}
	for k, x := range fields {
		out[k] = x
	}
	out[key] = v
	return out
}

// C15: a container's amount, received date and expiry are fixed once
// saved; a wrong amount is answered by a witnessed correction.
func TestContainerAmountAndDatesFixed(t *testing.T) {
	ctx := context.Background()
	k := kittest.New(t, Spec())
	d := k.Create(vet, "drug", "", map[string]string{"name": "SYNTH sedative", "schedule": "Schedule III", "unit": "mL"})
	base := map[string]string{"number": "SYNTH-B1", "received": "2026-11-01", "expires": "2027-11-01", "amount": "10"}
	c := k.Create(vet, "container", d.ID, base)
	if err := k.Try(vet, "entry", c.ID, map[string]string{"on": "2026-12-01", "kind": Administered, "amount": "5", "patient": "SYNTH Rex", "by": "SYNTH Dr Vale"}); err != nil {
		t.Fatal(err)
	}
	for _, ch := range []struct{ key, v string }{{"amount", "1.00"}, {"received", "2026-12-02"}, {"expires", "2027-12-01"},
		{"number", "SYNTH-B9"}, {"lot", "SYNTH-LOT-2"}} {
		k.Tick()
		if _, err := k.Svc.Update(ctx, k.As(vet), c.ID, c.Version, withField(base, ch.key, ch.v)); !kittest.Is(err, recordkit.ErrConflict) {
			t.Fatalf("container %s changed to %s: %v", ch.key, ch.v, err)
		}
	}
	k.Tick()
	if _, err := k.Svc.Update(ctx, k.As(vet), c.ID, c.Version, withField(withField(base, "amount", "10.00"), "supplier", "SYNTH Supply Co")); err != nil {
		t.Fatalf("supplier edited: %v", err)
	}
	if b := k.Report(vet, "balances"); len(b.Rows) != 1 || b.Rows[0][5] != "10.00" || b.Rows[0][6] != "5.00 mL" {
		t.Fatalf("balances %+v", b)
	}
}

// tryMove moves a record's status as r and returns the error.
func tryMove(k *kittest.Kit, r authz.Role, rec recordkit.Record, status string) error {
	k.Tick()
	_, err := k.Svc.Move(context.Background(), k.As(r), rec.ID, rec.Version, status)
	return err
}

// C17: a container that still holds drug is not moved to empty or
// disposed; what is left is first logged, witnessed.
func TestContainerEmptiedOnlyAtZero(t *testing.T) {
	k := kittest.New(t, Spec())
	d := k.Create(vet, "drug", "", map[string]string{"name": "SYNTH opioid", "schedule": "Schedule II", "unit": "mL"})
	c := k.Create(vet, "container", d.ID, map[string]string{"number": "SYNTH-H-001", "received": "2026-11-01", "expires": "2027-11-01", "amount": "5"})
	if err := k.Try(vet, "entry", c.ID, map[string]string{"on": "2026-12-07", "kind": Administered, "amount": "0.50", "patient": "SYNTH Rex", "by": "SYNTH Dr Vale"}); err != nil {
		t.Fatal(err)
	}
	if err := tryMove(k, vet, c, "empty"); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("emptied with 4.50 left: %v", err)
	}
	c = k.Move(vet, c, "quarantined")
	if err := tryMove(k, authz.RoleAdmin, c, "disposed"); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("disposed with 4.50 left: %v", err)
	}
	if b := k.Report(vet, "balances"); len(b.Rows) != 1 || b.Rows[0][6] != "4.50 mL" {
		t.Fatalf("balances %+v", b)
	}
	if err := k.Try(vet, "entry", c.ID, map[string]string{"on": "2026-12-07", "kind": Disposed, "amount": "4.50", "by": "SYNTH Dr Vale", "witness": "SYNTH Tech Rowe"}); err != nil {
		t.Fatal(err)
	}
	k.Move(authz.RoleAdmin, c, "disposed")
	if w := k.Report(vet, "witnessed"); len(w.Rows) != 1 || w.Rows[0][3] != Disposed || w.Rows[0][4] != "4.50 mL" {
		t.Fatalf("witnessed %+v", w)
	}

	e := k.Create(vet, "container", d.ID, map[string]string{"number": "SYNTH-H-002", "received": "2026-11-01", "expires": "2027-11-01", "amount": "2"})
	if err := k.Try(vet, "entry", e.ID, map[string]string{"on": "2026-12-07", "kind": Administered, "amount": "2", "patient": "SYNTH Bo", "by": "SYNTH Dr Vale"}); err != nil {
		t.Fatal(err)
	}
	e = k.Move(vet, e, "empty")
	// An empty container takes no entry, not even a witnessed count-over
	// correction: it would hold drug no report lists. It goes back in use
	// first.
	for _, in := range []map[string]string{
		{"on": "2026-12-07", "kind": Over, "amount": "3", "by": "SYNTH Dr Vale", "witness": "SYNTH Tech Rowe"},
		{"on": "2026-12-07", "kind": Returned, "amount": "1", "by": "SYNTH Dr Vale"},
	} {
		if err := k.Try(vet, "entry", e.ID, in); !kittest.Is(err, recordkit.ErrConflict) {
			t.Fatalf("entry %s on an empty container: %v", in["kind"], err)
		}
	}
	e = k.Move(vet, e, "in_use")
	if err := k.Try(vet, "entry", e.ID, map[string]string{"on": "2026-12-07", "kind": Over, "amount": "3", "by": "SYNTH Dr Vale", "witness": "SYNTH Tech Rowe"}); err != nil {
		t.Fatalf("count over on a container back in use: %v", err)
	}
	if b := k.Report(vet, "balances"); len(b.Rows) != 1 || b.Rows[0][6] != "3.00 mL" {
		t.Fatalf("balances after the count %+v", b)
	}
}

// C20: the balance is checked in the order the entries happened, so a
// back-dated dose the container could not have held that day is refused.
func TestBackDatedEntry(t *testing.T) {
	k := kittest.New(t, Spec())
	d := k.Create(vet, "drug", "", map[string]string{"name": "SYNTH sedative", "schedule": "Schedule III", "unit": "mL"})
	c := k.Create(vet, "container", d.ID, map[string]string{"number": "SYNTH-B2", "received": "2026-11-27", "expires": "2027-11-27", "amount": "10.00"})
	entry := func(f map[string]string) error {
		f["by"] = "SYNTH Dr Vale"
		if !patientEntry(f["kind"]) {
			f["witness"] = "SYNTH Tech Rowe"
		} else {
			f["patient"] = "SYNTH Rex"
		}
		return k.Try(vet, "entry", c.ID, f)
	}
	if err := entry(map[string]string{"on": "2026-12-06", "kind": Over, "amount": "5.00"}); err != nil {
		t.Fatal(err)
	}
	if err := entry(map[string]string{"on": "2026-12-02", "kind": Administered, "amount": "12.00"}); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("back-dated dose above what was held: %v", err)
	}
	if err := entry(map[string]string{"on": "2026-12-07", "kind": Over, "amount": "1.00", "time": "17:00"}); err != nil {
		t.Fatal(err)
	}
	if err := entry(map[string]string{"on": "2026-12-07", "kind": Administered, "amount": "15.50", "time": "09:00"}); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("dose before the day's count over: %v", err)
	}
	if err := entry(map[string]string{"on": "2026-12-07", "kind": Administered, "amount": "15.50", "time": "18:00"}); err != nil {
		t.Fatalf("dose after the day's count over: %v", err)
	}
	l := k.Report(vet, "log")
	if len(l.Rows) != 4 || l.Rows[1][10] != "15.00" || l.Rows[2][10] != "16.00" || l.Rows[3][10] != "0.50" {
		t.Fatalf("running log %+v", l)
	}
	for _, r := range l.Rows {
		if r[10] != "" && r[10][0] == '-' {
			t.Fatalf("running log below zero %+v", l)
		}
	}
}
