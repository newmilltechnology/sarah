package paysvc

import (
	"context"
	"testing"
	"time"

	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/processor/fakeproc"
	"newmill-platform/internal/phiguard"
)

const synthLease = "5c5c5c5c-0000-4000-8000-0000000000aa"

func rent(period string) payments.Charge {
	return payments.Charge{TenantID: synthTenant, AccountRef: synthLease, Kind: "rent", Period: period,
		DueOn: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Amount: payments.Dollars(150000), Synthetic: true, CreatedAt: synthNow}
}

// TestRentOnAnAccount runs a property layer's month on this service: rent
// posted by a job, a late fee, part paid onto the lease by a resident, the
// rest written off, and the lease's ledger read back.
func TestRentOnAnAccount(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	c, ok, err := f.svc.PostCharge(ctx, rent("2026-12"))
	if err != nil || !ok || c.ID == "" {
		t.Fatalf("PostCharge = %+v, %v, %v", c, ok, err)
	}
	if _, ok, err := f.svc.PostCharge(ctx, rent("2026-12")); ok || err != nil {
		t.Errorf("same month again = %v, %v; want nothing added", ok, err)
	}
	late := rent("2026-12")
	late.Kind, late.Amount = payments.LateFee, payments.Dollars(5000)
	if _, ok, err := f.svc.PostCharge(ctx, late); !ok || err != nil {
		t.Fatalf("late fee = %v, %v", ok, err)
	}
	p, err := f.svc.TakePayment(ctx, desk, PaymentInput{Party: Party{CustomerID: synthClient, AccountID: synthLease},
		Amount: payments.Dollars(100000), Method: payments.Card, Token: fakeproc.TokenOK})
	if err != nil || p.Status != payments.Succeeded || p.AccountRef != synthLease {
		t.Fatalf("payment onto the lease = %+v, %v", p, err)
	}
	if _, err := f.svc.WriteOff(ctx, desk, Party{AccountID: synthLease}, payments.Dollars(55000)); code(err) != phiguard.ErrForbidden {
		t.Errorf("desk write-off err = %v", err)
	}
	if _, err := f.svc.WriteOff(ctx, admin, Party{AccountID: synthLease}, payments.Dollars(-1)); code(err) != phiguard.ErrInvalid {
		t.Errorf("negative write-off err = %v", err)
	}
	wo, err := f.svc.WriteOff(ctx, admin, Party{AccountID: synthLease}, payments.Dollars(55000))
	if err != nil || wo.Kind != payments.WriteOff || wo.Amount != payments.Dollars(-55000) {
		t.Fatalf("write-off = %+v, %v", wo, err)
	}
	l, err := f.svc.AccountLedger(ctx, admin, synthLease)
	if err != nil || len(l.Charges) != 3 || len(l.Payments) != 1 || l.Balance != payments.Dollars(0) {
		t.Fatalf("AccountLedger = %+v, %v; want 3 charges, 1 payment, 0 owed", l, err)
	}
	// The resident's own ledger holds none of the lease's rows.
	if own, err := f.svc.Ledger(ctx, admin, synthClient); err != nil || len(own.Charges)+len(own.Payments) != 0 {
		t.Errorf("customer ledger = %+v, %v; want empty", own, err)
	}
	// A clinician on no care team cannot read a lease's ledger.
	if _, err := f.svc.AccountLedger(ctx, offTem, synthLease); code(err) != phiguard.ErrNotFound {
		t.Errorf("clinician account ledger err = %v, want not_found", err)
	}
	ev := chain(t, f.log)
	if !has(ev, ActionLedgerRead, OutcomeAllowed) || !has(ev, ActionChargeCreate, OutcomeDenied) {
		t.Error("account reads or denied write-off not audited")
	}
}

func TestPostChargeChecks(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	bad := rent("2026-13")
	if _, _, err := f.svc.PostCharge(ctx, bad); code(err) != phiguard.ErrInvalid {
		t.Errorf("bad period err = %v", err)
	}
	nobody := rent("2026-12")
	nobody.AccountRef = ""
	if _, _, err := f.svc.PostCharge(ctx, nobody); code(err) != phiguard.ErrInvalid {
		t.Errorf("nobody owes err = %v", err)
	}
	voided := rent("2026-12")
	at := synthNow
	voided.Voided, voided.VoidedAt = true, &at
	if _, _, err := f.svc.PostCharge(ctx, voided); code(err) != phiguard.ErrInvalid {
		t.Errorf("posting a voided charge err = %v", err)
	}
	f.cfg.c.Enabled = false
	if _, _, err := f.svc.PostCharge(ctx, rent("2026-12")); code(err) != phiguard.ErrForbidden {
		t.Errorf("posting while off err = %v", err)
	}
	if _, err := f.svc.AccountLedger(ctx, admin, "SYNTH"); code(err) != phiguard.ErrInvalid {
		t.Errorf("bad account id err = %v", err)
	}
	if _, err := f.svc.TakePayment(ctx, desk, PaymentInput{Amount: payments.Dollars(100), Method: payments.Cash}); code(err) != phiguard.ErrInvalid {
		t.Errorf("payment from nobody err = %v", err)
	}
}

// TestPostChargeKeepsCallerID: an invoice issue that is retried posts its
// charge once. The caller's id is kept, and a repeat of it adds nothing even
// when nothing else would mark it a duplicate (a one-off fee with no booking
// or period).
func TestPostChargeKeepsCallerID(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	const id = "5c5c5c5c-0000-4000-8000-0000000000c1"
	fee := payments.Charge{ID: id, TenantID: synthTenant, AccountRef: synthLease, Kind: payments.Fee,
		Amount: payments.Dollars(2500), Synthetic: true, CreatedAt: synthNow}
	c, ok, err := f.svc.PostCharge(ctx, fee)
	if err != nil || !ok || c.ID != id {
		t.Fatalf("PostCharge = %+v, %v, %v; want the caller's id kept", c, ok, err)
	}
	if _, ok, err := f.svc.PostCharge(ctx, fee); ok || err != nil {
		t.Errorf("retry = %v, %v; want nothing added", ok, err)
	}
	other := fee
	other.ID = ""
	if _, ok, err := f.svc.PostCharge(ctx, other); !ok || err != nil {
		t.Errorf("a second fee with a new id = %v, %v; want added", ok, err)
	}
	bad := fee
	bad.ID = "SYNTH-1"
	if _, _, err := f.svc.PostCharge(ctx, bad); code(err) != phiguard.ErrInvalid {
		t.Errorf("non-uuid id err = %v", err)
	}
	l, err := f.svc.AccountLedger(ctx, admin, synthLease)
	if err != nil || len(l.Charges) != 2 || l.Balance != payments.Dollars(5000) {
		t.Fatalf("AccountLedger = %+v, %v; want 2 fees", l, err)
	}
}
