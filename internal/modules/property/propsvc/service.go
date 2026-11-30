package propsvc

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/guard"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/payments/processor"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
)

// Object types, as the core decision and the audit chain see them.
const (
	ObjectProperty = "property"
	ObjectUnit     = "property_unit"
	ObjectResident = "property_resident"
	ObjectLease    = "property_lease"
	ObjectCharge   = "property_charge"
	ObjectPayment  = "property_payment"
	ObjectRequest  = "property_request"
	ObjectDocument = "property_document"
	ObjectVendor   = "property_vendor"
)

// Audit actions. Ids only: no name, address, amount, token or text ever
// enters the chain.
const (
	ActionPropertyCreate = "property.property_create"
	ActionPropertyUpdate = "property.property_update"
	ActionUnitCreate     = "property.unit_create"
	ActionUnitUpdate     = "property.unit_update"
	ActionResidentCreate = "property.resident_create"
	ActionResidentUpdate = "property.resident_update"
	ActionResidentRead   = "property.resident_read"
	ActionLeaseCreate    = "property.lease_create"
	ActionLeaseActivate  = "property.lease_activate"
	ActionLeaseEnd       = "property.lease_end"
	ActionLeaseRead      = "property.lease_read"
	ActionChargeCreate   = "property.charge_create"
	ActionChargeVoid     = "property.charge_void"
	ActionPaymentTake    = "property.payment_take"
	ActionPaymentRefund  = "property.payment_refund"
	ActionLedgerRead     = "property.ledger_read"
	ActionRequestOpen    = "property.request_open"
	ActionRequestMove    = "property.request_move"
	ActionRequestRead    = "property.request_read"
	ActionDocumentAdd    = "property.document_add"
	ActionDocumentRead   = "property.document_read"
	ActionRentPost       = "property.rent_post"
	ActionRequestApprove = "property.request_approve"
	ActionRequestDecline = "property.request_decline"
	ActionRequestAssign  = "property.request_assign"
	ActionVendorCreate   = "property.vendor_create"
	ActionVendorUpdate   = "property.vendor_update"
	ActionVendorRead     = "property.vendor_read"
)

// Audit outcomes.
const (
	OutcomeAllowed   = "allowed"
	OutcomeDenied    = "denied"
	OutcomeError     = "error"
	OutcomeSucceeded = "succeeded"
	OutcomeFailed    = "failed"
	OutcomeUnknown   = "unknown"
)

const auditSource = "property"

// Errors a caller sees: codes only.
var (
	// ErrOff is returned for a change while the business has the module off.
	ErrOff = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	// ErrForbidden is returned when the module's own rule refuses an actor
	// the core allowed (a void, refund or credit by anyone but an admin).
	ErrForbidden = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	// ErrInvalid is returned for a bad value, a move the record's state does
	// not allow, or a duplicate.
	ErrInvalid = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	// ErrNotFoundClient is returned for a record the actor cannot see or
	// that does not exist.
	ErrNotFoundClient = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	// ErrInternal is returned when a store, the processor or the audit
	// chain fails.
	ErrInternal = &phiguard.ClientError{Code: phiguard.ErrInternal}
)

// ConfigSource gives a business's property settings; the wiring reads them
// from the core with property.LoadConfig.
type ConfigSource interface {
	Config(ctx context.Context, tenantID string) (property.Config, error)
}

// Service is the property module's service.
type Service struct {
	store  Store
	guard  *guard.Guard
	writer *audit.Writer
	proc   processor.Processor
	config ConfigSource
	clock  func() time.Time
	people People // nil: the store's rows carry every field (SetPeople)
}

// NewService returns a Service; every argument but clock is required.
func NewService(store Store, policies guard.Policies, writer *audit.Writer, proc processor.Processor, config ConfigSource, clock func() time.Time) (*Service, error) {
	if store == nil || policies == nil || writer == nil || proc == nil || config == nil {
		return nil, errors.New("propsvc: store, policies, audit writer, processor and config are required")
	}
	g, err := guard.New(policies, writer, auditSource)
	if err != nil {
		return nil, err
	}
	if clock == nil {
		clock = time.Now
	}
	return &Service{store: store, guard: g, writer: writer, proc: proc, config: config, clock: clock}, nil
}

func (s *Service) now() time.Time { return s.clock().UTC() }

func (s *Service) record(ctx context.Context, tenantID, actorID, action, objType, objID, outcome string) error {
	if err := s.writer.Record(ctx, audit.Event{
		TenantID: tenantID, ActorUserID: actorID, Action: action,
		ObjectType: objType, ObjectID: objID, Outcome: outcome, Source: auditSource,
	}); err != nil {
		return ErrInternal
	}
	return nil
}

// step is one guarded operation on one object.
type step struct {
	action    string
	objType   string
	objID     string
	class     phiguard.Class
	act       authz.Action
	hidden    bool // a refused read reads as not found
	adminOnly bool // the module's own rule on top of the core's
	needsOn   bool // refused while the module is off
}

// allow runs the core decision, then the module's own rules. Every refusal
// is audited, by the guard or here.
func (s *Service) allow(ctx context.Context, a authz.Actor, st step) error {
	if err := s.guard.Check(ctx, a.TenantID, a, st.act,
		authz.Object{TenantID: a.TenantID, Type: st.objType, ID: st.objID},
		st.class, guard.CheckOptions{Hidden: st.hidden}); err != nil {
		return err
	}
	if st.adminOnly && a.Role != authz.RoleAdmin {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, st.objID, OutcomeDenied)
		return ErrForbidden
	}
	if st.needsOn {
		cfg, err := s.config.Config(ctx, a.TenantID)
		if err != nil {
			_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, st.objID, OutcomeError)
			return ErrInternal
		}
		if !cfg.Enabled {
			_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, st.objID, OutcomeDenied)
			return ErrOff
		}
	}
	return nil
}

// deny audits a refusal for a bad value and returns ErrInvalid.
func (s *Service) deny(ctx context.Context, a authz.Actor, st step) error {
	_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, st.objID, OutcomeDenied)
	return ErrInvalid
}

// commit audits the allowed change, makes it, and maps a store error to a
// client code, auditing the failure.
func (s *Service) commit(ctx context.Context, a authz.Actor, st step, do func() error) error {
	if err := s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, st.objID, OutcomeAllowed); err != nil {
		return err
	}
	return s.mapped(ctx, a, st, do())
}

func (s *Service) mapped(ctx context.Context, a authz.Actor, st step, err error) error {
	if err == nil {
		return nil
	}
	if _, ok := property.IsFieldError(err); ok {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, st.objID, OutcomeDenied)
		return ErrInvalid
	}
	for _, e := range []error{ErrDuplicate, ErrConflict, ErrAlreadyVoided, ErrNotPending, ErrNotRefundable, ErrRefundTooLarge} {
		if errors.Is(err, e) {
			_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, st.objID, OutcomeDenied)
			return ErrInvalid
		}
	}
	if errors.Is(err, ErrNotFound) {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, st.objID, OutcomeDenied)
		return ErrNotFoundClient
	}
	_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, st.objID, OutcomeError)
	return ErrInternal
}

// load fetches one record by id for a guarded step: a malformed id or a
// missing record is not found, audited.
func load[T any](ctx context.Context, s *Service, a authz.Actor, objType, id string, get func() (T, error)) (T, error) {
	var zero T
	if !ids.IsUUID(id) || a.TenantID == "" {
		return zero, ErrNotFoundClient
	}
	v, err := get()
	if errors.Is(err, ErrNotFound) {
		return zero, s.guard.NotFound(ctx, a.TenantID, a, authz.Object{TenantID: a.TenantID, Type: objType, ID: id})
	}
	if err != nil {
		return zero, ErrInternal
	}
	return v, nil
}

func newID() (string, error) {
	id, err := ids.NewUUID()
	if err != nil {
		return "", ErrInternal
	}
	return id, nil
}
