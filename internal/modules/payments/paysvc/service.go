package paysvc

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/guard"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/processor"
	"newmill-platform/internal/phiguard"
)

// ServiceName is the name the payments module publishes its *Service under
// in the module registry, for the modules after it.
const ServiceName = "payments"

// Audit labels. Ids only: an amount, a token or a processor reference
// never enters the chain.
const (
	ActionChargeCreate = "payment.charge_create"
	ActionChargeVoid   = "payment.charge_void"
	ActionTake         = "payment.take"
	ActionRefund       = "payment.refund"
	ActionLedgerRead   = "payment.ledger_read"

	ObjectCharge   = "payment_charge"
	ObjectPayment  = "payment"
	ObjectCustomer = "customer"
	ObjectAccount  = "payment_account"

	OutcomeAllowed   = "allowed"
	OutcomeSucceeded = "succeeded"
	OutcomeFailed    = "failed"
	OutcomeUnknown   = "unknown"
	OutcomeDenied    = "denied"
	OutcomeError     = "error"

	auditSource = "payments"
)

// Errors a caller sees: codes only.
var (
	// ErrOff is returned for a change while the business has payments off.
	ErrOff = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	// ErrForbidden is returned when the module's own rule refuses an actor
	// the core allowed (a void or refund by anyone but an admin).
	ErrForbidden = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	// ErrInvalid is returned for a bad amount, method, token or id.
	ErrInvalid = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	// ErrNotFoundClient is returned for a charge or payment the actor
	// cannot see or that does not exist.
	ErrNotFoundClient = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	// ErrInternal is returned when a store, the processor or the audit
	// chain fails. For a card payment whose outcome is unknown, the payment
	// stays pending.
	ErrInternal = &phiguard.ClientError{Code: phiguard.ErrInternal}
)

// ConfigSource gives a business's payments settings; the wiring reads them
// from the core with payments.LoadConfig.
type ConfigSource interface {
	Config(ctx context.Context, tenantID string) (payments.Config, error)
}

// Ledger is one customer's or one account's charges, payments and balance.
type Ledger struct {
	Charges  []payments.Charge
	Payments []payments.Payment
	Balance  payments.Money
}

// Party names who owes: a customer, an account (a lease, say), or both.
// At least one is set; a balance is kept per account when there is one,
// else per customer.
type Party struct {
	CustomerID string
	AccountID  string
}

func (p Party) valid() bool {
	if p.CustomerID == "" && p.AccountID == "" {
		return false
	}
	return (p.CustomerID == "" || ids.IsUUID(p.CustomerID)) && (p.AccountID == "" || ids.IsUUID(p.AccountID))
}

// PaymentInput is what the desk enters to take a payment.
type PaymentInput struct {
	Party
	BookingRef string // may be empty
	Amount     payments.Money
	Method     payments.Method
	// Token is the payment-method token from the processor's hosted card
	// fields; card payments only. It is passed to the processor and never
	// stored or logged.
	Token string
}

// Service is the payments module's service.
type Service struct {
	store  Store
	guard  *guard.Guard
	writer *audit.Writer
	proc   processor.Processor
	config ConfigSource
	prices payments.PriceLookup
	clock  func() time.Time
}

// NewService returns a Service; every argument but clock is required.
func NewService(store Store, policies guard.Policies, writer *audit.Writer, proc processor.Processor, config ConfigSource, prices payments.PriceLookup, clock func() time.Time) (*Service, error) {
	if store == nil || policies == nil || writer == nil || proc == nil || config == nil || prices == nil {
		return nil, errors.New("paysvc: store, policies, audit writer, processor, config and prices are required")
	}
	g, err := guard.New(policies, writer, auditSource)
	if err != nil {
		return nil, err
	}
	if clock == nil {
		clock = time.Now
	}
	return &Service{store: store, guard: g, writer: writer, proc: proc, config: config, prices: prices, clock: clock}, nil
}

func (s *Service) record(ctx context.Context, tenantID, actorID, action, objectType, objectID, outcome string) error {
	if err := s.writer.Record(ctx, audit.Event{
		TenantID: tenantID, ActorUserID: actorID, Action: action,
		ObjectType: objectType, ObjectID: objectID, Outcome: outcome, Source: auditSource,
	}); err != nil {
		return ErrInternal
	}
	return nil
}

// check runs the core decision for a P1 object owed by customerID, which is
// empty for a row on an account alone.
func (s *Service) check(ctx context.Context, a authz.Actor, act authz.Action, objType, objID, customerID string, hidden bool) error {
	return s.guard.Check(ctx, a.TenantID, a, act,
		authz.Object{TenantID: a.TenantID, Type: objType, ID: objID, ClientRef: customerID},
		phiguard.P1, guard.CheckOptions{Hidden: hidden})
}

// on reports whether the business has payments on.
func (s *Service) on(ctx context.Context, tenantID string) (payments.Config, error) {
	cfg, err := s.config.Config(ctx, tenantID)
	if err != nil {
		return payments.Config{}, ErrInternal
	}
	if !cfg.Enabled {
		return cfg, ErrOff
	}
	return cfg, nil
}

// RecordOutcome adds what is owed for a booking outcome, if the business's
// fee rules say anything is owed. It is called by the module's
// event listener, not by a person, so it is audited with no actor. A second
// call for the same outcome adds nothing and reports false.
func (s *Service) RecordOutcome(ctx context.Context, o payments.BookingOutcome) (payments.Charge, bool, error) {
	if !ids.IsUUID(o.TenantID) || !ids.IsUUID(o.BookingID) || !(Party{o.CustomerRef, o.AccountRef}).valid() {
		return payments.Charge{}, false, ErrInvalid
	}
	cfg, err := s.config.Config(ctx, o.TenantID)
	if err != nil {
		return payments.Charge{}, false, ErrInternal
	}
	c, ok, err := payments.FeeFor(ctx, cfg, s.prices, o)
	if err != nil {
		_ = s.record(ctx, o.TenantID, "", ActionChargeCreate, ObjectCharge, o.BookingID, OutcomeError)
		return payments.Charge{}, false, ErrInternal
	}
	if !ok {
		return payments.Charge{}, false, nil
	}
	if c.ID, err = ids.NewUUID(); err != nil {
		return payments.Charge{}, false, ErrInternal
	}
	if err := s.record(ctx, o.TenantID, "", ActionChargeCreate, ObjectCharge, c.ID, OutcomeAllowed); err != nil {
		return payments.Charge{}, false, err
	}
	switch err := s.store.InsertCharge(ctx, c, ""); {
	case err == nil:
		return c, true, nil
	case errors.Is(err, ErrDuplicate):
		return payments.Charge{}, false, nil
	default:
		_ = s.record(ctx, o.TenantID, "", ActionChargeCreate, ObjectCharge, c.ID, OutcomeError)
		return payments.Charge{}, false, ErrInternal
	}
}

// PostCharge adds a charge an industry layer worked out by its own rules
// (a month's rent, a late fee). It is called by that module's job, not by a
// person, so it is audited with no actor. The caller may set the ID (a
// uuid) so that a retry posts nothing twice; an empty ID is set here. A
// second charge with the same ID, or of the same kind for the same booking,
// or for the same account (or customer) and period, adds nothing and reports
// false, whatever else it says. A charge refused by validation, or an ID
// that is not a uuid, is ErrInvalid; while payments are off, ErrOff.
func (s *Service) PostCharge(ctx context.Context, c payments.Charge) (payments.Charge, bool, error) {
	if !ids.IsUUID(c.TenantID) || (c.ID != "" && !ids.IsUUID(c.ID)) {
		return payments.Charge{}, false, ErrInvalid
	}
	if c.ID == "" {
		var err error
		if c.ID, err = ids.NewUUID(); err != nil {
			return payments.Charge{}, false, ErrInternal
		}
	}
	if _, err := s.on(ctx, c.TenantID); err != nil {
		_ = s.record(ctx, c.TenantID, "", ActionChargeCreate, ObjectCharge, c.ID, OutcomeDenied)
		return payments.Charge{}, false, err
	}
	if c.Voided || c.Validate() != nil {
		_ = s.record(ctx, c.TenantID, "", ActionChargeCreate, ObjectCharge, c.ID, OutcomeDenied)
		return payments.Charge{}, false, ErrInvalid
	}
	if err := s.record(ctx, c.TenantID, "", ActionChargeCreate, ObjectCharge, c.ID, OutcomeAllowed); err != nil {
		return payments.Charge{}, false, err
	}
	switch err := s.store.InsertCharge(ctx, c, ""); {
	case err == nil:
		return c, true, nil
	case errors.Is(err, ErrDuplicate):
		return payments.Charge{}, false, nil
	default:
		_ = s.record(ctx, c.TenantID, "", ActionChargeCreate, ObjectCharge, c.ID, OutcomeError)
		return payments.Charge{}, false, ErrInternal
	}
}

// AddAdjustment adds a manual charge (positive) or credit (negative) for a
// party. The core's P1 write rule applies, then the module's own: admin
// only.
func (s *Service) AddAdjustment(ctx context.Context, a authz.Actor, who Party, amount payments.Money) (payments.Charge, error) {
	return s.manual(ctx, a, who, payments.Adjustment, amount)
}

// WriteOff gives up on amount (positive) of what a party owes: it adds a
// write-off, a credit, to the ledger. Admin only, as for an adjustment.
func (s *Service) WriteOff(ctx context.Context, a authz.Actor, who Party, amount payments.Money) (payments.Charge, error) {
	if amount.Cents <= 0 {
		return payments.Charge{}, ErrInvalid
	}
	return s.manual(ctx, a, who, payments.WriteOff, payments.Money{Cents: -amount.Cents, Currency: amount.Currency})
}

// manual adds a charge a person enters: an adjustment or a write-off.
func (s *Service) manual(ctx context.Context, a authz.Actor, who Party, kind payments.ChargeKind, amount payments.Money) (payments.Charge, error) {
	id, err := ids.NewUUID()
	if err != nil {
		return payments.Charge{}, ErrInternal
	}
	if !who.valid() {
		return payments.Charge{}, ErrInvalid
	}
	if err := s.check(ctx, a, authz.ActionWrite, ObjectCharge, id, who.CustomerID, false); err != nil {
		return payments.Charge{}, err
	}
	if a.Role != authz.RoleAdmin {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionChargeCreate, ObjectCharge, id, OutcomeDenied)
		return payments.Charge{}, ErrForbidden
	}
	if _, err := s.on(ctx, a.TenantID); err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionChargeCreate, ObjectCharge, id, OutcomeDenied)
		return payments.Charge{}, err
	}
	c := payments.Charge{
		ID: id, TenantID: a.TenantID, CustomerRef: who.CustomerID, AccountRef: who.AccountID, Kind: kind,
		Amount: amount, Synthetic: true, CreatedAt: s.clock().UTC(),
	}
	if err := c.Validate(); err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionChargeCreate, ObjectCharge, id, OutcomeDenied)
		return payments.Charge{}, ErrInvalid
	}
	if err := s.record(ctx, a.TenantID, a.UserID, ActionChargeCreate, ObjectCharge, id, OutcomeAllowed); err != nil {
		return payments.Charge{}, err
	}
	if err := s.store.InsertCharge(ctx, c, a.UserID); err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionChargeCreate, ObjectCharge, id, OutcomeError)
		return payments.Charge{}, ErrInternal
	}
	return c, nil
}

// VoidCharge voids a charge: it stays on the ledger, marked void, and no
// longer counts. Admin only.
func (s *Service) VoidCharge(ctx context.Context, a authz.Actor, chargeID string) error {
	if !ids.IsUUID(chargeID) || a.TenantID == "" {
		return ErrNotFoundClient
	}
	c, err := s.store.GetCharge(ctx, a.TenantID, chargeID)
	if errors.Is(err, ErrNotFound) {
		return s.guard.NotFound(ctx, a.TenantID, a, authz.Object{TenantID: a.TenantID, Type: ObjectCharge, ID: chargeID})
	}
	if err != nil {
		return ErrInternal
	}
	if err := s.check(ctx, a, authz.ActionWrite, ObjectCharge, chargeID, c.CustomerRef, false); err != nil {
		return err
	}
	if a.Role != authz.RoleAdmin {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionChargeVoid, ObjectCharge, chargeID, OutcomeDenied)
		return ErrForbidden
	}
	if err := s.record(ctx, a.TenantID, a.UserID, ActionChargeVoid, ObjectCharge, chargeID, OutcomeAllowed); err != nil {
		return err
	}
	switch err := s.store.VoidCharge(ctx, a.TenantID, chargeID, a.UserID, s.clock().UTC()); {
	case err == nil:
		return nil
	case errors.Is(err, ErrAlreadyVoided):
		return ErrInvalid
	default:
		_ = s.record(ctx, a.TenantID, a.UserID, ActionChargeVoid, ObjectCharge, chargeID, OutcomeError)
		return ErrInternal
	}
}

// TakePayment records a payment from a customer or onto an account. A card payment is saved as
// pending first, then sent to the processor with the hosted-fields token,
// then finished as succeeded or failed (a decline is a failed payment, not
// an error). When the processor's answer is unknown the payment stays
// pending and ErrInternal is returned. Cash and check payments succeed at
// once.
func (s *Service) TakePayment(ctx context.Context, a authz.Actor, in PaymentInput) (payments.Payment, error) {
	id, err := ids.NewUUID()
	if err != nil {
		return payments.Payment{}, ErrInternal
	}
	key, err := ids.NewUUID()
	if err != nil {
		return payments.Payment{}, ErrInternal
	}
	if !in.Party.valid() {
		return payments.Payment{}, ErrInvalid
	}
	if err := s.check(ctx, a, authz.ActionWrite, ObjectPayment, id, in.CustomerID, false); err != nil {
		return payments.Payment{}, err
	}
	if _, err := s.on(ctx, a.TenantID); err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionTake, ObjectPayment, id, OutcomeDenied)
		return payments.Payment{}, err
	}
	now := s.clock().UTC()
	p := payments.Payment{
		ID: id, TenantID: a.TenantID, CustomerRef: in.CustomerID, AccountRef: in.AccountID, BookingRef: in.BookingRef,
		Amount: in.Amount, Method: in.Method, Status: payments.Succeeded, IdempotencyKey: key,
		Synthetic: true, CreatedAt: now, UpdatedAt: now,
	}
	if in.Method == payments.Card {
		p.Status = payments.Pending
	}
	if err := p.Validate(); err != nil || (in.Method == payments.Card) == (in.Token == "") {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionTake, ObjectPayment, id, OutcomeDenied)
		return payments.Payment{}, ErrInvalid
	}
	if err := s.record(ctx, a.TenantID, a.UserID, ActionTake, ObjectPayment, id, OutcomeAllowed); err != nil {
		return payments.Payment{}, err
	}
	procName := ""
	if in.Method == payments.Card {
		procName = s.proc.Name()
	}
	if err := s.store.InsertPayment(ctx, p, procName, a.UserID); err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionTake, ObjectPayment, id, OutcomeError)
		return payments.Payment{}, ErrInternal
	}
	if in.Method != payments.Card {
		return p, nil
	}
	res, err := s.proc.Charge(ctx, processor.ChargeRequest{
		IdempotencyKey: key, Amount: in.Amount, PaymentMethodToken: in.Token, Reference: id,
	})
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionTake, ObjectPayment, id, OutcomeUnknown)
		return p, ErrInternal
	}
	done, err := s.store.FinishPayment(ctx, a.TenantID, id, res.Status, res.ProcessorRef, res.DeclineCode, s.clock().UTC())
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionTake, ObjectPayment, id, OutcomeError)
		return p, ErrInternal
	}
	outcome := OutcomeSucceeded
	if done.Status == payments.Failed {
		outcome = OutcomeFailed
	}
	if err := s.record(ctx, a.TenantID, a.UserID, ActionTake, ObjectPayment, id, outcome); err != nil {
		return done, err
	}
	return done, nil
}

// Refund gives back part or all of a payment. Admin only. A card payment is
// refunded through the processor first; cash and check refunds are recorded
// as given back by hand.
func (s *Service) Refund(ctx context.Context, a authz.Actor, paymentID string, amount payments.Money) (payments.Payment, error) {
	if !ids.IsUUID(paymentID) || a.TenantID == "" {
		return payments.Payment{}, ErrNotFoundClient
	}
	p, err := s.store.GetPayment(ctx, a.TenantID, paymentID)
	if errors.Is(err, ErrNotFound) {
		return payments.Payment{}, s.guard.NotFound(ctx, a.TenantID, a, authz.Object{TenantID: a.TenantID, Type: ObjectPayment, ID: paymentID})
	}
	if err != nil {
		return payments.Payment{}, ErrInternal
	}
	if err := s.check(ctx, a, authz.ActionWrite, ObjectPayment, paymentID, p.CustomerRef, false); err != nil {
		return payments.Payment{}, err
	}
	if a.Role != authz.RoleAdmin {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionRefund, ObjectPayment, paymentID, OutcomeDenied)
		return payments.Payment{}, ErrForbidden
	}
	left := p.Amount.Cents - p.Refunded.Cents
	refundable := p.Status == payments.Succeeded || p.Status == payments.PartlyRefunded
	if !refundable || amount.Currency != payments.USD || amount.Cents <= 0 || amount.Cents > left {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionRefund, ObjectPayment, paymentID, OutcomeDenied)
		return payments.Payment{}, ErrInvalid
	}
	refundID, err := ids.NewUUID()
	if err != nil {
		return payments.Payment{}, ErrInternal
	}
	key, err := ids.NewUUID()
	if err != nil {
		return payments.Payment{}, ErrInternal
	}
	if err := s.record(ctx, a.TenantID, a.UserID, ActionRefund, ObjectPayment, paymentID, OutcomeAllowed); err != nil {
		return payments.Payment{}, err
	}
	ref := ""
	if p.Method == payments.Card {
		res, err := s.proc.Refund(ctx, processor.RefundRequest{IdempotencyKey: key, ProcessorRef: p.ProcessorRef, Amount: amount})
		if err != nil {
			_ = s.record(ctx, a.TenantID, a.UserID, ActionRefund, ObjectPayment, paymentID, OutcomeError)
			return payments.Payment{}, ErrInternal
		}
		ref = res.RefundRef
	}
	out, err := s.store.AddRefund(ctx, Refund{
		ID: refundID, TenantID: a.TenantID, PaymentID: paymentID, Amount: amount, RefundRef: ref,
		IdempotencyKey: key, By: a.UserID, Synthetic: p.Synthetic, At: s.clock().UTC(),
	})
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionRefund, ObjectPayment, paymentID, OutcomeError)
		return payments.Payment{}, ErrInternal
	}
	return out, nil
}

// Ledger returns a customer's own charges, payments and balance (the rows
// on no account) to an actor the core's P1 read rule allows. Every call is
// audited.
func (s *Service) Ledger(ctx context.Context, a authz.Actor, customerID string) (Ledger, error) {
	if !ids.IsUUID(customerID) {
		return Ledger{}, ErrInvalid
	}
	return s.ledger(ctx, a, ObjectCustomer, customerID, customerID, s.store.ListForCustomer)
}

// AccountLedger returns one account's charges, payments and balance, as
// Ledger does for a customer.
func (s *Service) AccountLedger(ctx context.Context, a authz.Actor, accountID string) (Ledger, error) {
	if !ids.IsUUID(accountID) {
		return Ledger{}, ErrInvalid
	}
	return s.ledger(ctx, a, ObjectAccount, accountID, "", s.store.ListForAccount)
}

func (s *Service) ledger(ctx context.Context, a authz.Actor, objType, objID, customerID string,
	list func(ctx context.Context, tenantID, id string) ([]payments.Charge, []payments.Payment, error)) (Ledger, error) {
	if err := s.check(ctx, a, authz.ActionRead, objType, objID, customerID, true); err != nil {
		return Ledger{}, err
	}
	cs, ps, err := list(ctx, a.TenantID, objID)
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionLedgerRead, objType, objID, OutcomeError)
		return Ledger{}, ErrInternal
	}
	bal, err := payments.Balance(cs, ps)
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionLedgerRead, objType, objID, OutcomeError)
		return Ledger{}, ErrInternal
	}
	if err := s.record(ctx, a.TenantID, a.UserID, ActionLedgerRead, objType, objID, OutcomeAllowed); err != nil {
		return Ledger{}, err
	}
	return Ledger{Charges: cs, Payments: ps, Balance: bal}, nil
}
