package paypg

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/paysvc"
)

// TestAccountsLive stores and reads charges and payments on an account (a
// lease): open kinds, a period and due date, the one-per-month rule, a
// write-off, and the split between account and customer listings.
func TestAccountsLive(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	s := e.store
	lease, resident := uuid(t), uuid(t)
	due := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rent := payments.Charge{ID: uuid(t), TenantID: e.tenantA, AccountRef: lease, Kind: "rent", Period: "2026-12",
		DueOn: due, Amount: payments.Dollars(150000), Synthetic: true, CreatedAt: synthAt}
	if err := s.InsertCharge(ctx, rent, ""); err != nil {
		t.Fatalf("rent: %v", err)
	}
	got, err := s.GetCharge(ctx, e.tenantA, rent.ID)
	if err != nil || got != rent {
		t.Fatalf("GetCharge = %+v, %v; want %+v", got, err, rent)
	}
	again := rent
	again.ID = uuid(t)
	if err := s.InsertCharge(ctx, again, ""); !errors.Is(err, paysvc.ErrDuplicate) {
		t.Errorf("second rent for the month err = %v", err)
	}
	next := again
	next.Period = "2027-01"
	if err := s.InsertCharge(ctx, next, ""); err != nil {
		t.Errorf("next month: %v", err)
	}
	wo := payments.Charge{ID: uuid(t), TenantID: e.tenantA, AccountRef: lease, Kind: payments.WriteOff,
		Amount: payments.Dollars(-1000), Synthetic: true, CreatedAt: synthAt}
	if err := s.InsertCharge(ctx, wo, e.userA); err != nil {
		t.Errorf("write-off: %v", err)
	}
	own := payments.Charge{ID: uuid(t), TenantID: e.tenantA, CustomerRef: resident, Kind: payments.Fee,
		Amount: payments.Dollars(2500), Synthetic: true, CreatedAt: synthAt}
	if err := s.InsertCharge(ctx, own, ""); err != nil {
		t.Errorf("customer's own fee: %v", err)
	}
	// A retried post with the same id (an invoice issued twice) is a
	// duplicate, though a one-off fee has no booking or period to match.
	if err := s.InsertCharge(ctx, own, ""); !errors.Is(err, paysvc.ErrDuplicate) {
		t.Errorf("same id again err = %v", err)
	}
	p := payment(t, e.tenantA, resident, payments.Cash, payments.Succeeded, 50000)
	p.AccountRef = lease
	if err := s.InsertPayment(ctx, p, "", ""); err != nil {
		t.Fatalf("payment onto the lease: %v", err)
	}
	cs, ps, err := s.ListForAccount(ctx, e.tenantA, lease)
	if err != nil || len(cs) != 3 || len(ps) != 1 || ps[0].CustomerRef != resident || ps[0].AccountRef != lease {
		t.Fatalf("ListForAccount = %d charges, %+v, %v", len(cs), ps, err)
	}
	bal, err := payments.Balance(cs, ps)
	if err != nil || bal != payments.Dollars(249000) {
		t.Errorf("lease balance = %v, %v; want 2490.00", bal, err)
	}
	cs, ps, err = s.ListForCustomer(ctx, e.tenantA, resident)
	if err != nil || len(cs) != 1 || cs[0].ID != own.ID || len(ps) != 0 {
		t.Errorf("ListForCustomer = %+v, %+v, %v; want only the own fee", cs, ps, err)
	}
	if cs, _, _ := s.ListForAccount(ctx, e.tenantB, lease); len(cs) != 0 {
		t.Error("other tenant listed this tenant's account")
	}
}
