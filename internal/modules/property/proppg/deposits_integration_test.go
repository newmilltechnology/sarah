package proppg

import (
	"context"
	"testing"

	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
)

// The deposit statement against PostgreSQL: items are added and voided
// until the lease is settled; settling checks the lease has ended and that
// the totals still match, writes the adjustment and the settlement at once,
// and then nothing on the statement changes.
func TestDepositStatementLive(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	s, a, b := e.store, e.tenantA, e.tenantB
	propID, unitID, resID, leaseID := newID(t), newID(t), newID(t), newID(t)
	want(t, "property", s.InsertProperty(ctx, synthProperty(a, propID), e.userA), nil)
	want(t, "unit", s.InsertUnit(ctx, synthUnit(a, propID, unitID, "2B"), e.userA), nil)
	want(t, "resident", s.InsertResident(ctx, synthResident(a, resID, "SYNTH Ada"), e.userA), nil)
	want(t, "lease", s.InsertLease(ctx, synthLease(a, unitID, leaseID, resID), e.userA), nil)
	want(t, "activate", s.ActivateLease(ctx, a, leaseID), nil)
	dep := property.Charge{ID: newID(t), TenantID: a, LeaseID: leaseID, Kind: property.DepositCharge, Amount: payments.Dollars(150000),
		DueOn: day(2026, 9, 15), Synthetic: true, CreatedAt: synthNow}
	want(t, "deposit charge", s.InsertCharge(ctx, dep, e.userA), nil)

	item := func(text string, cents int64) property.DepositItem {
		return property.DepositItem{ID: newID(t), TenantID: a, LeaseID: leaseID, Description: text, Amount: payments.Dollars(cents),
			Synthetic: true, CreatedAt: synthNow}
	}
	carpet, wrong := item("SYNTH carpet cleaning", 12500), item("SYNTH wrong", 999)
	want(t, "item", s.InsertDepositItem(ctx, carpet, e.userA), nil)
	want(t, "item 2", s.InsertDepositItem(ctx, wrong, e.userA), nil)
	other := item("SYNTH other", 100)
	other.TenantID = b
	want(t, "item on another tenant's lease", s.InsertDepositItem(ctx, other, ""), propsvc.ErrNotFound)
	want(t, "void", s.VoidDepositItem(ctx, a, wrong.ID), nil)
	want(t, "void again", s.VoidDepositItem(ctx, a, wrong.ID), propsvc.ErrAlreadyVoided)
	if _, err := s.GetDepositItem(ctx, b, carpet.ID); err != propsvc.ErrNotFound {
		t.Errorf("another tenant read an item: %v", err)
	}
	list, err := s.DepositItems(ctx, a, leaseID)
	voided := map[string]bool{}
	for _, d := range list {
		voided[d.Description] = d.Voided
	}
	if err != nil || len(list) != 2 || voided["SYNTH carpet cleaning"] || !voided["SYNTH wrong"] {
		t.Fatalf("items %+v %v", list, err)
	}

	adj := property.Charge{ID: newID(t), TenantID: a, LeaseID: leaseID, Kind: property.Adjustment, Amount: payments.Dollars(12500 - 150000),
		DueOn: day(2026, 12, 5), Synthetic: true, CreatedAt: synthNow}
	st := property.DepositSettlement{ID: newID(t), TenantID: a, LeaseID: leaseID, SettledOn: day(2026, 12, 5), Held: payments.Dollars(150000),
		Deductions: payments.Dollars(12500), ChargeID: adj.ID, Synthetic: true, CreatedAt: synthNow}
	want(t, "settle a started lease", s.SettleDeposit(ctx, st, &adj, e.userA), propsvc.ErrConflict)
	want(t, "end", s.EndLease(ctx, a, leaseID, day(2026, 11, 30)), nil)
	stale := st
	stale.Deductions = payments.Dollars(13499)
	staleAdj := adj
	staleAdj.Amount = payments.Dollars(13499 - 150000)
	want(t, "settle with stale totals", s.SettleDeposit(ctx, stale, &staleAdj, e.userA), propsvc.ErrConflict)
	want(t, "settle", s.SettleDeposit(ctx, st, &adj, e.userA), nil)
	again := st
	again.ID = newID(t)
	againAdj := adj
	againAdj.ID = newID(t)
	again.ChargeID = againAdj.ID
	want(t, "settle twice", s.SettleDeposit(ctx, again, &againAdj, e.userA), propsvc.ErrConflict)
	want(t, "item after settling", s.InsertDepositItem(ctx, item("SYNTH late", 100), e.userA), propsvc.ErrConflict)
	want(t, "void after settling", s.VoidDepositItem(ctx, a, carpet.ID), propsvc.ErrConflict)

	got, ok, err := s.DepositSettlement(ctx, a, leaseID)
	if err != nil || !ok || got.ChargeID != adj.ID || got.Held.Cents != 150000 || got.Deductions.Cents != 12500 || !got.SettledOn.Equal(day(2026, 12, 5)) {
		t.Fatalf("settlement %+v %v %v", got, ok, err)
	}
	if _, ok, err := s.DepositSettlement(ctx, b, leaseID); ok || err != nil {
		t.Errorf("another tenant sees the settlement: %v %v", ok, err)
	}
	cs, ps, err := s.Ledger(ctx, a, leaseID)
	if bal, _ := property.Balance(cs, ps); err != nil || bal.Cents != 150000-150000+12500 {
		t.Errorf("ledger balance %d %v", bal.Cents, err)
	}
}
