package invsvc

import (
	"context"
	"sort"
	"time"

	"newmill-platform/internal/authz"
	inv "newmill-platform/internal/modules/invoicing"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/paysvc"
)

// How much of an issued invoice is paid. Nothing is stored: payments keeps
// one balance per account (else per customer), not per charge, so an
// invoice's share is worked out from the ledger (Nicky's pick, 2026-11-23,
// "Worked out from the ledger"). Every credit on the ledger (payments kept,
// write-offs, credit adjustments) pays the oldest-due charges first, the
// invoice's charge among them.

// PaidState is how much of an invoice is paid.
type PaidState string

const (
	Unpaid   PaidState = "unpaid"
	PartPaid PaidState = "part_paid"
	Paid     PaidState = "paid"
	// Voided is a void invoice: nothing is owed on it.
	Voided PaidState = "void"
)

// Payment is an issued invoice's paid status.
type Payment struct {
	State       PaidState
	Paid        payments.Money
	Outstanding payments.Money
}

// Allocate applies a ledger's credits to its positive charges, oldest due
// first (a charge with no due date counts from the day it was made; ties go
// by when it was made, then by id), and returns what is still owed on each
// charge that is not voided, by id.
func Allocate(l paysvc.Ledger) map[string]int64 {
	var credit int64
	for _, p := range l.Payments {
		switch p.Status {
		case payments.Succeeded, payments.Refunded, payments.PartlyRefunded:
			credit += p.Amount.Cents - p.Refunded.Cents
		}
	}
	var owed []payments.Charge
	for _, c := range l.Charges {
		switch {
		case c.Voided:
		case c.Amount.Cents < 0:
			credit -= c.Amount.Cents
		default:
			owed = append(owed, c)
		}
	}
	due := func(c payments.Charge) time.Time {
		if !c.DueOn.IsZero() {
			return c.DueOn
		}
		t := c.CreatedAt.UTC()
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	}
	sort.SliceStable(owed, func(i, j int) bool {
		di, dj := due(owed[i]), due(owed[j])
		if !di.Equal(dj) {
			return di.Before(dj)
		}
		if !owed[i].CreatedAt.Equal(owed[j].CreatedAt) {
			return owed[i].CreatedAt.Before(owed[j].CreatedAt)
		}
		return owed[i].ID < owed[j].ID
	})
	out := make(map[string]int64, len(owed))
	for _, c := range owed {
		applied := min(credit, c.Amount.Cents)
		if applied < 0 {
			applied = 0
		}
		credit -= applied
		out[c.ID] = c.Amount.Cents - applied
	}
	return out
}

// InvoicePayment returns how much of an issued or void invoice is paid. It
// reads the party's ledger through payments, which checks and audits that
// read on its own; the invoice's own read is checked first.
func (s *Service) InvoicePayment(ctx context.Context, a authz.Actor, id string) (Payment, error) {
	i, err := s.loadInvoice(ctx, a, authz.ActionRead, id)
	if err != nil {
		return Payment{}, err
	}
	switch i.Status {
	case inv.InvoiceVoid:
		return Payment{State: Voided, Paid: payments.Dollars(0), Outstanding: payments.Dollars(0)}, nil
	case inv.InvoiceIssued:
	default:
		return Payment{}, ErrInvalid
	}
	var l paysvc.Ledger
	if i.AccountRef != "" {
		l, err = s.d.Charges.AccountLedger(ctx, a, i.AccountRef)
	} else {
		l, err = s.d.Charges.Ledger(ctx, a, i.CustomerRef)
	}
	if err != nil {
		return Payment{}, err
	}
	left, ok := Allocate(l)[i.ChargeID]
	if !ok {
		// The charge is missing or voided outside invoicing: say so as an
		// internal fault, never as paid.
		return Payment{}, ErrInternal
	}
	p := Payment{Outstanding: payments.Dollars(left), Paid: payments.Dollars(i.Total.Cents - left)}
	switch {
	case left == 0:
		p.State = Paid
	case left == i.Total.Cents:
		p.State = Unpaid
	default:
		p.State = PartPaid
	}
	return p, nil
}
