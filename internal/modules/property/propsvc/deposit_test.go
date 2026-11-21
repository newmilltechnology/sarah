package propsvc

import (
	"context"
	"testing"

	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
)

// The move-out statement: the desk itemizes deductions on a started lease,
// the administrator settles once it has ended, the ledger then shows the
// refund due, and recording the refund brings it to zero. After settling
// nothing changes.
func TestDepositStatement(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	if _, err := f.svc.AddCharge(ctx, desk, w.lease.ID, property.DepositCharge, payments.Dollars(150000), date(2026, 9, 15)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.TakePayment(ctx, desk, PaymentInput{LeaseID: w.lease.ID, Amount: payments.Dollars(150000), Method: payments.Check}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddCharge(ctx, desk, w.lease.ID, property.OtherFee, payments.Dollars(5000), date(2026, 11, 1)); err != nil {
		t.Fatal(err)
	}
	carpet, err := f.svc.AddDepositItem(ctx, desk, w.lease.ID, "  SYNTH carpet cleaning  ", payments.Dollars(12500))
	if err != nil || carpet.Description != "SYNTH carpet cleaning" {
		t.Fatalf("item %+v %v", carpet, err)
	}
	wrong, err := f.svc.AddDepositItem(ctx, desk, w.lease.ID, "SYNTH wrong", payments.Dollars(999))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct {
		text  string
		cents int64
	}{{"", 100}, {"SYNTH x", 0}, {"SYNTH x", -5}, {"SYNTH\nx", 100}} {
		if _, err := f.svc.AddDepositItem(ctx, desk, w.lease.ID, bad.text, payments.Dollars(bad.cents)); code(err) != phiguard.ErrInvalid {
			t.Errorf("bad item %+v: %v", bad, err)
		}
	}
	if err := f.svc.VoidDepositItem(ctx, desk, wrong.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.VoidDepositItem(ctx, desk, wrong.ID); code(err) != phiguard.ErrInvalid {
		t.Errorf("voided twice: %v", err)
	}

	d, err := f.svc.Deposit(ctx, desk, w.lease.ID)
	// Held 1,500.00, deductions 125.00, the ledger owes 50.00: 1,325.00 back.
	if err != nil || d.Held.Cents != 150000 || d.Deductions.Cents != 12500 || d.Balance.Cents != 5000 || d.Result.Cents != 132500 || len(d.Items) != 2 || d.Settlement != nil {
		t.Fatalf("draft %+v %v", d, err)
	}
	if _, err := f.svc.SettleDeposit(ctx, admin, w.lease.ID, date(2026, 12, 5)); code(err) != phiguard.ErrInvalid {
		t.Errorf("settled a started lease: %v", err)
	}
	if _, err := f.svc.EndLease(ctx, desk, w.lease.ID, date(2026, 11, 30)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SettleDeposit(ctx, desk, w.lease.ID, date(2026, 12, 5)); code(err) != phiguard.ErrForbidden {
		t.Errorf("desk settled: %v", err)
	}
	d, err = f.svc.SettleDeposit(ctx, admin, w.lease.ID, date(2026, 12, 5))
	if err != nil || d.Settlement == nil || d.Settlement.ChargeID == "" || d.Balance.Cents != -132500 || d.Result.Cents != 132500 {
		t.Fatalf("settled %+v %v", d, err)
	}
	if _, err := f.svc.SettleDeposit(ctx, admin, w.lease.ID, date(2026, 12, 6)); code(err) != phiguard.ErrInvalid {
		t.Errorf("settled twice: %v", err)
	}
	if _, err := f.svc.AddDepositItem(ctx, desk, w.lease.ID, "SYNTH late", payments.Dollars(100)); code(err) != phiguard.ErrInvalid {
		t.Errorf("item after settling: %v", err)
	}
	if err := f.svc.VoidDepositItem(ctx, desk, carpet.ID); code(err) != phiguard.ErrInvalid {
		t.Errorf("void after settling: %v", err)
	}
	if _, err := f.svc.RecordDepositRefund(ctx, desk, w.lease.ID, date(2026, 12, 6)); code(err) != phiguard.ErrForbidden {
		t.Errorf("desk refunded: %v", err)
	}
	if _, err := f.svc.RecordDepositRefund(ctx, admin, w.lease.ID, date(2026, 12, 6)); err != nil {
		t.Fatal(err)
	}
	if d, _ = f.svc.Deposit(ctx, admin, w.lease.ID); d.Balance.Cents != 0 || d.Result.Cents != 0 {
		t.Errorf("after refund %+v", d)
	}
	if _, err := f.svc.RecordDepositRefund(ctx, admin, w.lease.ID, date(2026, 12, 7)); code(err) != phiguard.ErrInvalid {
		t.Errorf("refunded twice: %v", err)
	}
	events := chain(t, f.log)
	for _, want := range []string{ActionDepositItemAdd, ActionDepositItemVoid, ActionDepositRead, ActionDepositSettle, ActionDepositRefund} {
		if !has(events, want, OutcomeAllowed) {
			t.Errorf("no allowed %s", want)
		}
	}
}

// Deductions above the deposit leave the rest owed, which puts the lease
// on Arrears; an unsettled deposit holds erasure.
func TestDepositOwedAndErasureHold(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	if _, err := f.svc.AddCharge(ctx, desk, w.lease.ID, property.DepositCharge, payments.Dollars(10000), date(2026, 9, 15)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.TakePayment(ctx, desk, PaymentInput{LeaseID: w.lease.ID, Amount: payments.Dollars(10000), Method: payments.Cash}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.EndLease(ctx, desk, w.lease.ID, date(2026, 10, 1)); err != nil {
		t.Fatal(err)
	}
	if open, err := f.svc.depositOpen(ctx, synthTenant, w.lease.ID); err != nil || !open {
		t.Fatalf("deposit open %v %v", open, err)
	}
	if _, err := f.svc.AddDepositItem(ctx, desk, w.lease.ID, "SYNTH broken window", payments.Dollars(30000)); err != nil {
		t.Fatal(err)
	}
	d, err := f.svc.SettleDeposit(ctx, admin, w.lease.ID, date(2026, 10, 10))
	if err != nil || d.Result.Cents != -20000 || d.Balance.Cents != 20000 {
		t.Fatalf("settled %+v %v", d, err)
	}
	if open, _ := f.svc.depositOpen(ctx, synthTenant, w.lease.ID); open {
		t.Error("still open after settling")
	}
	arrears, err := f.svc.Arrears(ctx, admin)
	if err != nil || len(arrears) != 1 || arrears[0].Balance.Cents != 20000 {
		t.Errorf("arrears %+v %v", arrears, err)
	}
	if _, err := f.svc.RecordDepositRefund(ctx, admin, w.lease.ID, date(2026, 10, 11)); code(err) != phiguard.ErrInvalid {
		t.Errorf("refund when owed: %v", err)
	}
}
