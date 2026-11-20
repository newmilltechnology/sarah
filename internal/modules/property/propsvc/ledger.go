package propsvc

import (
	"context"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/processor"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
)

// Ledger is a lease's charges, payments and balance.
type Ledger struct {
	Charges  []property.Charge
	Payments []property.Payment
	Balance  payments.Money
}

// LeaseLedger returns a lease's ledger. The read is audited.
func (s *Service) LeaseLedger(ctx context.Context, a authz.Actor, leaseID string) (Ledger, error) {
	if _, err := load(ctx, s, a, ObjectLease, leaseID, func() (property.Lease, error) { return s.store.GetLease(ctx, a.TenantID, leaseID) }); err != nil {
		return Ledger{}, err
	}
	st := step{action: ActionLedgerRead, objType: ObjectLease, objID: leaseID, class: phiguard.P1, act: authz.ActionRead, hidden: true}
	if err := s.allow(ctx, a, st); err != nil {
		return Ledger{}, err
	}
	cs, ps, err := s.store.Ledger(ctx, a.TenantID, leaseID)
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, leaseID, OutcomeError)
		return Ledger{}, ErrInternal
	}
	bal, err := property.Balance(cs, ps)
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, leaseID, OutcomeError)
		return Ledger{}, ErrInternal
	}
	return Ledger{Charges: cs, Payments: ps, Balance: bal}, s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, leaseID, OutcomeAllowed)
}

// AddCharge adds a deposit, fee or adjustment to a lease. Rent and late fees
// are posted by the rent job only. An adjustment (a credit or a correction)
// is admin only.
func (s *Service) AddCharge(ctx context.Context, a authz.Actor, leaseID string, kind property.ChargeKind, amount payments.Money, dueOn time.Time) (property.Charge, error) {
	if _, err := load(ctx, s, a, ObjectLease, leaseID, func() (property.Lease, error) { return s.store.GetLease(ctx, a.TenantID, leaseID) }); err != nil {
		return property.Charge{}, err
	}
	id, err := newID()
	if err != nil {
		return property.Charge{}, err
	}
	st := step{action: ActionChargeCreate, objType: ObjectCharge, objID: id, class: phiguard.P1, act: authz.ActionWrite,
		needsOn: true, adminOnly: kind == property.Adjustment}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Charge{}, err
	}
	c := property.Charge{ID: id, TenantID: a.TenantID, LeaseID: leaseID, Kind: kind, Amount: amount, DueOn: dueOn,
		Synthetic: true, CreatedAt: s.now()}
	if kind == property.RentCharge || kind == property.LateFee || c.Validate() != nil {
		return property.Charge{}, s.deny(ctx, a, st)
	}
	return c, s.commit(ctx, a, st, func() error { return s.store.InsertCharge(ctx, c, a.UserID) })
}

// VoidCharge voids a charge: it stays on the ledger, marked void, and no
// longer counts. Admin only.
func (s *Service) VoidCharge(ctx context.Context, a authz.Actor, chargeID string) error {
	if _, err := load(ctx, s, a, ObjectCharge, chargeID, func() (property.Charge, error) { return s.store.GetCharge(ctx, a.TenantID, chargeID) }); err != nil {
		return err
	}
	st := step{action: ActionChargeVoid, objType: ObjectCharge, objID: chargeID, class: phiguard.P1, act: authz.ActionWrite, adminOnly: true}
	if err := s.allow(ctx, a, st); err != nil {
		return err
	}
	return s.commit(ctx, a, st, func() error { return s.store.VoidCharge(ctx, a.TenantID, chargeID, a.UserID, s.now()) })
}

// PaymentInput is what the office enters to take a payment.
type PaymentInput struct {
	LeaseID    string
	ResidentID string // may be empty; must be on the lease when set
	Amount     payments.Money
	Method     payments.Method
	// Token is the payment-method token from the processor's hosted card
	// fields; card payments only. It goes to the processor and is never
	// stored or logged.
	Token string
}

// TakePayment records a payment on a lease, as the payments module does: a
// card payment is saved pending, sent to the processor, then finished as
// succeeded or failed; an unknown outcome leaves it pending and returns
// ErrInternal. Cash and check succeed at once. Card payments need the
// business's take-card-payments setting.
func (s *Service) TakePayment(ctx context.Context, a authz.Actor, in PaymentInput) (property.Payment, error) {
	l, err := load(ctx, s, a, ObjectLease, in.LeaseID, func() (property.Lease, error) { return s.store.GetLease(ctx, a.TenantID, in.LeaseID) })
	if err != nil {
		return property.Payment{}, err
	}
	id, err := newID()
	if err != nil {
		return property.Payment{}, err
	}
	key, err := newID()
	if err != nil {
		return property.Payment{}, err
	}
	st := step{action: ActionPaymentTake, objType: ObjectPayment, objID: id, class: phiguard.P1, act: authz.ActionWrite, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Payment{}, err
	}
	cfg, err := s.config.Config(ctx, a.TenantID)
	if err != nil {
		return property.Payment{}, ErrInternal
	}
	now := s.now()
	p := property.Payment{ID: id, TenantID: a.TenantID, LeaseID: in.LeaseID, ResidentID: in.ResidentID,
		Amount: in.Amount, Method: in.Method, Status: payments.Succeeded, IdempotencyKey: key,
		Refunded: payments.Dollars(0), Synthetic: true, CreatedAt: now, UpdatedAt: now}
	card := in.Method == payments.Card
	if card {
		p.Status = payments.Pending
	}
	if p.Validate() != nil || card == (in.Token == "") || (card && !cfg.TakeCards) ||
		(in.ResidentID != "" && !l.HasResident(in.ResidentID)) || l.Status == property.Draft {
		return property.Payment{}, s.deny(ctx, a, st)
	}
	procName := ""
	if card {
		procName = s.proc.Name()
	}
	if err := s.commit(ctx, a, st, func() error { return s.store.InsertPayment(ctx, p, procName, a.UserID) }); err != nil {
		return property.Payment{}, err
	}
	if !card {
		return p, nil
	}
	res, err := s.proc.Charge(ctx, processor.ChargeRequest{IdempotencyKey: key, Amount: in.Amount, PaymentMethodToken: in.Token, Reference: id})
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, id, OutcomeUnknown)
		return p, ErrInternal
	}
	done, err := s.store.FinishPayment(ctx, a.TenantID, id, res.Status, res.ProcessorRef, res.DeclineCode, s.now())
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, id, OutcomeError)
		return p, ErrInternal
	}
	outcome := OutcomeSucceeded
	if done.Status == payments.Failed {
		outcome = OutcomeFailed
	}
	return done, s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, id, outcome)
}

// Refund gives back part or all of a payment. Admin only. A card payment is
// refunded through the processor first.
func (s *Service) Refund(ctx context.Context, a authz.Actor, paymentID string, amount payments.Money) (property.Payment, error) {
	p, err := load(ctx, s, a, ObjectPayment, paymentID, func() (property.Payment, error) { return s.store.GetPayment(ctx, a.TenantID, paymentID) })
	if err != nil {
		return property.Payment{}, err
	}
	st := step{action: ActionPaymentRefund, objType: ObjectPayment, objID: paymentID, class: phiguard.P1, act: authz.ActionWrite, adminOnly: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Payment{}, err
	}
	left := p.Amount.Cents - p.Refunded.Cents
	refundable := p.Status == payments.Succeeded || p.Status == payments.PartlyRefunded
	if !refundable || amount.Currency != payments.USD || amount.Cents <= 0 || amount.Cents > left {
		return property.Payment{}, s.deny(ctx, a, st)
	}
	refundID, err := newID()
	if err != nil {
		return property.Payment{}, err
	}
	key, err := newID()
	if err != nil {
		return property.Payment{}, err
	}
	if err := s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, paymentID, OutcomeAllowed); err != nil {
		return property.Payment{}, err
	}
	ref := ""
	if p.Method == payments.Card {
		res, err := s.proc.Refund(ctx, processor.RefundRequest{IdempotencyKey: key, ProcessorRef: p.ProcessorRef, Amount: amount})
		if err != nil {
			_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, paymentID, OutcomeError)
			return property.Payment{}, ErrInternal
		}
		ref = res.RefundRef
	}
	var out property.Payment
	err = s.mapped(ctx, a, st, func() error {
		var err error
		out, err = s.store.AddRefund(ctx, Refund{ID: refundID, TenantID: a.TenantID, PaymentID: paymentID, Amount: amount,
			RefundRef: ref, IdempotencyKey: key, By: a.UserID, At: s.now()})
		return err
	}())
	return out, err
}
