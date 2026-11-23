package invsvc

import (
	"context"
	"testing"
	"time"

	inv "newmill-platform/internal/modules/invoicing"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/paysvc"
	"newmill-platform/internal/phiguard"
)

func TestAllocateOldestDueFirst(t *testing.T) {
	at := func(d int) time.Time { return time.Date(2026, 11, d, 12, 0, 0, 0, time.UTC) }
	c := func(id string, cents int64, due time.Time, made int) payments.Charge {
		return payments.Charge{ID: id, Amount: payments.Dollars(cents), DueOn: due, CreatedAt: at(made)}
	}
	l := paysvc.Ledger{
		Charges: []payments.Charge{
			c("b", 5000, day(2026, 12, 20), 3),
			c("a", 3000, day(2026, 12, 10), 5),
			c("fee", 1000, time.Time{}, 1), // no due date: counts from 1 Nov
			{ID: "void", Amount: payments.Dollars(9999), Voided: true, CreatedAt: at(1)},
			{ID: "wo", Kind: payments.WriteOff, Amount: payments.Dollars(-500), CreatedAt: at(6)},
		},
		Payments: []payments.Payment{
			{Amount: payments.Dollars(3000), Status: payments.Succeeded},
			{Amount: payments.Dollars(2000), Refunded: payments.Dollars(500), Status: payments.PartlyRefunded},
			{Amount: payments.Dollars(7000), Status: payments.Failed},
			{Amount: payments.Dollars(7000), Status: payments.Pending},
		},
	}
	// Credit: 3000 + 1500 + 500 = 5000. fee 1000 first, then a 3000, then
	// 1000 of b.
	got := Allocate(l)
	want := map[string]int64{"fee": 0, "a": 0, "b": 4000}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %d, want %d (%v)", k, got[k], v, got)
		}
	}
}

func TestInvoicePayment(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	first, _ := f.svc.CreateInvoice(ctx, desk, draft(synthCustomer)) // 190.00
	first, _ = f.svc.IssueInvoice(ctx, desk, first.ID)
	f.now = f.now.Add(48 * time.Hour)
	second, _ := f.svc.CreateInvoice(ctx, desk, draft(synthCustomer))
	second, _ = f.svc.IssueInvoice(ctx, desk, second.ID)
	state := func(id string) Payment {
		t.Helper()
		p, err := f.svc.InvoicePayment(ctx, desk, id)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := state(first.ID); p.State != Unpaid || p.Outstanding != payments.Dollars(19000) || p.Paid != payments.Dollars(0) {
		t.Fatalf("before = %+v", p)
	}
	take := func(cents int64) {
		t.Helper()
		if _, err := f.pay.TakePayment(ctx, desk, paysvc.PaymentInput{Party: paysvc.Party{CustomerID: synthCustomer},
			Amount: payments.Dollars(cents), Method: payments.Cash}); err != nil {
			t.Fatal(err)
		}
	}
	take(25000) // pays the first, 60.00 of the second
	if p := state(first.ID); p.State != Paid || p.Paid != payments.Dollars(19000) {
		t.Fatalf("first = %+v", p)
	}
	if p := state(second.ID); p.State != PartPaid || p.Outstanding != payments.Dollars(13000) {
		t.Fatalf("second = %+v", p)
	}
	// Voiding the first frees its credit for the second.
	if _, err := f.svc.VoidInvoice(ctx, admin, first.ID, "SYNTH"); err != nil {
		t.Fatal(err)
	}
	if p := state(first.ID); p.State != Voided {
		t.Fatalf("void = %+v", p)
	}
	if p := state(second.ID); p.State != Paid {
		t.Fatalf("second after void = %+v", p)
	}
	d, _ := f.svc.CreateInvoice(ctx, desk, draft(synthCustomer))
	if _, err := f.svc.InvoicePayment(ctx, desk, d.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("draft: %v", err)
	}
	if _, err := f.svc.InvoicePayment(ctx, clinician, second.ID); err != nil {
		t.Fatalf("on-team read: %v", err)
	}
	_ = inv.InvoiceIssued
}
