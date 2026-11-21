package propsvc

import (
	"context"
	"strings"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
)

// Audit actions of the move-out deposit statement. Ids only: no amount or
// description enters the chain.
const (
	ActionDepositRead     = "property.deposit_read"
	ActionDepositItemAdd  = "property.deposit_item_add"
	ActionDepositItemVoid = "property.deposit_item_void"
	ActionDepositSettle   = "property.deposit_settle"
	ActionDepositRefund   = "property.deposit_refund"
)

// DepositStatement is a lease's move-out deposit statement.
//
// Before settlement it is a draft: Result is what settling now would leave,
// Held less Deductions less what the ledger owes. After settlement Result
// is what the ledger says now. Either way a positive Result is a refund due
// to the residents and a negative one is still owed by them.
type DepositStatement struct {
	Lease      property.Lease
	Items      []property.DepositItem // voided ones too
	Held       payments.Money
	Deductions payments.Money
	Balance    payments.Money // the ledger now
	Settlement *property.DepositSettlement
	Result     payments.Money
}

func depositTotals(cs []property.Charge, items []property.DepositItem) (held, deductions int64) {
	for _, c := range cs {
		if c.Kind == property.DepositCharge && !c.Voided {
			held += c.Amount.Cents
		}
	}
	for _, d := range items {
		if !d.Voided {
			deductions += d.Amount.Cents
		}
	}
	return held, deductions
}

// statement builds a lease's statement from the store.
func (s *Service) statement(ctx context.Context, tenantID string, l property.Lease) (DepositStatement, error) {
	cs, ps, err := s.store.Ledger(ctx, tenantID, l.ID)
	if err != nil {
		return DepositStatement{}, err
	}
	bal, err := property.Balance(cs, ps)
	if err != nil {
		return DepositStatement{}, err
	}
	items, err := s.store.DepositItems(ctx, tenantID, l.ID)
	if err != nil {
		return DepositStatement{}, err
	}
	st, ok, err := s.store.DepositSettlement(ctx, tenantID, l.ID)
	if err != nil {
		return DepositStatement{}, err
	}
	held, deductions := depositTotals(cs, items)
	out := DepositStatement{Lease: l, Items: items, Held: payments.Dollars(held), Deductions: payments.Dollars(deductions), Balance: bal}
	if ok {
		out.Settlement = &st
		out.Result = payments.Dollars(-bal.Cents)
	} else {
		out.Result = payments.Dollars(held - deductions - bal.Cents)
	}
	return out, nil
}

// Deposit returns a lease's deposit statement. The read is audited.
func (s *Service) Deposit(ctx context.Context, a authz.Actor, leaseID string) (DepositStatement, error) {
	l, err := load(ctx, s, a, ObjectLease, leaseID, func() (property.Lease, error) { return s.store.GetLease(ctx, a.TenantID, leaseID) })
	if err != nil {
		return DepositStatement{}, err
	}
	st := step{action: ActionDepositRead, objType: ObjectLease, objID: leaseID, class: phiguard.P1, act: authz.ActionRead, hidden: true}
	if err := s.allow(ctx, a, st); err != nil {
		return DepositStatement{}, err
	}
	out, err := s.statement(ctx, a.TenantID, l)
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, leaseID, OutcomeError)
		return DepositStatement{}, ErrInternal
	}
	return out, s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, leaseID, OutcomeAllowed)
}

// AddDepositItem adds a deduction to a started or ended lease whose
// deposit is not yet settled. Administrator and front desk.
func (s *Service) AddDepositItem(ctx context.Context, a authz.Actor, leaseID, description string, amount payments.Money) (property.DepositItem, error) {
	l, err := load(ctx, s, a, ObjectLease, leaseID, func() (property.Lease, error) { return s.store.GetLease(ctx, a.TenantID, leaseID) })
	if err != nil {
		return property.DepositItem{}, err
	}
	id, err := newID()
	if err != nil {
		return property.DepositItem{}, err
	}
	st := step{action: ActionDepositItemAdd, objType: ObjectLease, objID: leaseID, class: phiguard.P1, act: authz.ActionWrite, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.DepositItem{}, err
	}
	d := property.DepositItem{ID: id, TenantID: a.TenantID, LeaseID: leaseID, Description: strings.TrimSpace(description),
		Amount: amount, Synthetic: true, CreatedAt: s.now()}
	if l.Status == property.Draft || d.Validate() != nil {
		return property.DepositItem{}, s.deny(ctx, a, st)
	}
	return d, s.commit(ctx, a, st, func() error { return s.store.InsertDepositItem(ctx, d, a.UserID) })
}

// VoidDepositItem takes a deduction off the statement before settlement.
// Administrator and front desk.
func (s *Service) VoidDepositItem(ctx context.Context, a authz.Actor, itemID string) error {
	d, err := load(ctx, s, a, ObjectLease, itemID, func() (property.DepositItem, error) { return s.store.GetDepositItem(ctx, a.TenantID, itemID) })
	if err != nil {
		return err
	}
	st := step{action: ActionDepositItemVoid, objType: ObjectLease, objID: d.LeaseID, class: phiguard.P1, act: authz.ActionWrite, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return err
	}
	return s.commit(ctx, a, st, func() error { return s.store.VoidDepositItem(ctx, a.TenantID, itemID) })
}

// SettleDeposit closes an ended lease's deposit on a date: one adjustment
// of the deductions less the deposit held goes on the ledger, and the items
// are fixed. Administrator only.
func (s *Service) SettleDeposit(ctx context.Context, a authz.Actor, leaseID string, on time.Time) (DepositStatement, error) {
	l, err := load(ctx, s, a, ObjectLease, leaseID, func() (property.Lease, error) { return s.store.GetLease(ctx, a.TenantID, leaseID) })
	if err != nil {
		return DepositStatement{}, err
	}
	id, err := newID()
	if err != nil {
		return DepositStatement{}, err
	}
	chargeID, err := newID()
	if err != nil {
		return DepositStatement{}, err
	}
	st := step{action: ActionDepositSettle, objType: ObjectLease, objID: leaseID, class: phiguard.P1, act: authz.ActionWrite, adminOnly: true, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return DepositStatement{}, err
	}
	draft, err := s.statement(ctx, a.TenantID, l)
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, leaseID, OutcomeError)
		return DepositStatement{}, ErrInternal
	}
	on = time.Date(on.Year(), on.Month(), on.Day(), 0, 0, 0, 0, time.UTC)
	now := s.now()
	set := property.DepositSettlement{ID: id, TenantID: a.TenantID, LeaseID: leaseID, SettledOn: on, Held: draft.Held,
		Deductions: draft.Deductions, Synthetic: true, CreatedAt: now}
	var adj *property.Charge
	if diff := draft.Deductions.Cents - draft.Held.Cents; diff != 0 {
		adj = &property.Charge{ID: chargeID, TenantID: a.TenantID, LeaseID: leaseID, Kind: property.Adjustment,
			Amount: payments.Dollars(diff), DueOn: on, Synthetic: true, CreatedAt: now}
		set.ChargeID = chargeID
	}
	if l.Status != property.Ended || draft.Settlement != nil || set.Validate() != nil || adj != nil && adj.Validate() != nil {
		return DepositStatement{}, s.deny(ctx, a, st)
	}
	if err := s.commit(ctx, a, st, func() error { return s.store.SettleDeposit(ctx, set, adj, a.UserID) }); err != nil {
		return DepositStatement{}, err
	}
	out, err := s.statement(ctx, a.TenantID, l)
	if err != nil {
		return DepositStatement{}, ErrInternal
	}
	return out, nil
}

// RecordDepositRefund records that the refund due on a settled deposit
// was sent, dated on: one adjustment that brings the ledger's credit to
// zero. Administrator only.
func (s *Service) RecordDepositRefund(ctx context.Context, a authz.Actor, leaseID string, on time.Time) (property.Charge, error) {
	l, err := load(ctx, s, a, ObjectLease, leaseID, func() (property.Lease, error) { return s.store.GetLease(ctx, a.TenantID, leaseID) })
	if err != nil {
		return property.Charge{}, err
	}
	id, err := newID()
	if err != nil {
		return property.Charge{}, err
	}
	st := step{action: ActionDepositRefund, objType: ObjectLease, objID: leaseID, class: phiguard.P1, act: authz.ActionWrite, adminOnly: true, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Charge{}, err
	}
	cur, err := s.statement(ctx, a.TenantID, l)
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, leaseID, OutcomeError)
		return property.Charge{}, ErrInternal
	}
	on = time.Date(on.Year(), on.Month(), on.Day(), 0, 0, 0, 0, time.UTC)
	c := property.Charge{ID: id, TenantID: a.TenantID, LeaseID: leaseID, Kind: property.Adjustment,
		Amount: payments.Dollars(-cur.Balance.Cents), DueOn: on, Synthetic: true, CreatedAt: s.now()}
	if cur.Settlement == nil || cur.Balance.Cents >= 0 || c.Validate() != nil {
		return property.Charge{}, s.deny(ctx, a, st)
	}
	return c, s.commit(ctx, a, st, func() error { return s.store.InsertCharge(ctx, c, a.UserID) })
}

// depositOpen reports whether a lease holds a deposit not yet settled,
// which keeps its residents from erasure: their statement is still owed.
func (s *Service) depositOpen(ctx context.Context, tenantID, leaseID string) (bool, error) {
	if _, ok, err := s.store.DepositSettlement(ctx, tenantID, leaseID); err != nil || ok {
		return false, err
	}
	cs, _, err := s.store.Ledger(ctx, tenantID, leaseID)
	if err != nil {
		return false, err
	}
	held, _ := depositTotals(cs, nil)
	return held > 0, nil
}
