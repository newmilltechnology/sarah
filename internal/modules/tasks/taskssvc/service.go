package taskssvc

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/guard"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/tasks"
	"newmill-platform/internal/phiguard"
)

// Object types, as the core decision and the audit chain see them.
const (
	ObjectItem         = "work_item"
	ObjectComment      = "work_item_comment"
	ObjectVendor       = "vendor"
	ObjectVendorMember = "vendor_member"
)

// Audit actions. Ids only: no title, text, name or contact detail ever
// enters the chain.
const (
	ActionItemOpen       = "tasks.item_open"
	ActionItemRead       = "tasks.item_read"
	ActionItemMove       = "tasks.item_move"
	ActionItemApprove    = "tasks.item_approve"
	ActionItemDecline    = "tasks.item_decline"
	ActionItemAssign     = "tasks.item_assign"
	ActionCommentAdd     = "tasks.comment_add"
	ActionCommentRead    = "tasks.comment_read"
	ActionVendorCreate   = "tasks.vendor_create"
	ActionVendorUpdate   = "tasks.vendor_update"
	ActionVendorRead     = "tasks.vendor_read"
	ActionMemberAdd      = "tasks.vendor_member_add"
	ActionMemberRemove   = "tasks.vendor_member_remove"
	ActionMineRead       = "tasks.mine_read"
	ActionMineMove       = "tasks.mine_move"
	ActionMineComment    = "tasks.mine_comment"
	ActionRequesterOpen  = "tasks.requester_open"
	ActionRequesterRead  = "tasks.requester_read"
	ActionRequesterNote  = "tasks.requester_comment"
	ActionRequesterErase = "tasks.requester_erase"
)

// Audit outcomes.
const (
	OutcomeAllowed = "allowed"
	OutcomeDenied  = "denied"
	OutcomeError   = "error"
)

// Audit sources: staff and assignees, and a requester through a layer's
// portal. A job's events carry its own source, "system:<name>".
const (
	auditSource     = "tasks"
	requesterSource = "tasks:requester"
)

// Errors a caller sees: codes only.
var (
	ErrForbidden      = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	ErrInvalid        = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	ErrNotFoundClient = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	ErrInternal       = &phiguard.ClientError{Code: phiguard.ErrInternal}
)

// Service is the tasks module's service.
type Service struct {
	store  Store
	guard  *guard.Guard
	writer *audit.Writer
	owners *tasks.Registry
	clock  func() time.Time
}

// New returns a Service; every argument but clock is required.
func New(store Store, policies guard.Policies, writer *audit.Writer, owners *tasks.Registry, clock func() time.Time) (*Service, error) {
	if store == nil || policies == nil || writer == nil || owners == nil {
		return nil, errors.New("taskssvc: store, policies, audit writer and owners are required")
	}
	g, err := guard.New(policies, writer, auditSource)
	if err != nil {
		return nil, err
	}
	if clock == nil {
		clock = time.Now
	}
	return &Service{store: store, guard: g, writer: writer, owners: owners, clock: clock}, nil
}

// Owners is the registry the build's modules add their owner types to.
func (s *Service) Owners() *tasks.Registry { return s.owners }

func (s *Service) now() time.Time { return s.clock().UTC().Truncate(time.Microsecond) }

func (s *Service) recordAs(ctx context.Context, tenantID, actorID, source, action, objType, objID, outcome string) error {
	if !ids.IsUUID(tenantID) {
		tenantID = ""
	}
	if !ids.IsUUID(actorID) {
		actorID = ""
	}
	if err := s.writer.Record(ctx, audit.Event{
		TenantID: tenantID, ActorUserID: actorID, Action: action,
		ObjectType: objType, ObjectID: objID, Outcome: outcome, Source: source,
	}); err != nil {
		return ErrInternal
	}
	return nil
}

func (s *Service) record(ctx context.Context, a authz.Actor, action, objType, objID, outcome string) error {
	return s.recordAs(ctx, a.TenantID, a.UserID, auditSource, action, objType, objID, outcome)
}

// step is one guarded staff operation on one object.
type step struct {
	action    string
	objType   string
	objID     string
	class     phiguard.Class
	clientRef string
	act       authz.Action
	hidden    bool // a refused read reads as not found
	adminOnly bool // the module's own rule on top of the core's
}

// allow runs the core decision, then the admin-only rule. Every refusal is
// audited, by the guard or here.
func (s *Service) allow(ctx context.Context, a authz.Actor, st step) error {
	if err := s.guard.Check(ctx, a.TenantID, a, st.act,
		authz.Object{TenantID: a.TenantID, Type: st.objType, ID: st.objID, ClientRef: st.clientRef},
		st.class, guard.CheckOptions{Hidden: st.hidden}); err != nil {
		return err
	}
	if st.adminOnly && a.Role != authz.RoleAdmin {
		_ = s.record(ctx, a, st.action, st.objType, st.objID, OutcomeDenied)
		return ErrForbidden
	}
	return nil
}

// deny audits a refusal and returns err.
func (s *Service) deny(ctx context.Context, a authz.Actor, st step, err error) error {
	_ = s.record(ctx, a, st.action, st.objType, st.objID, OutcomeDenied)
	return err
}

// fail audits an error and returns ErrInternal.
func (s *Service) fail(ctx context.Context, a authz.Actor, st step) error {
	_ = s.record(ctx, a, st.action, st.objType, st.objID, OutcomeError)
	return ErrInternal
}

// commit audits the allowed change, makes it, and maps a store error to a
// client code, auditing the failure.
func (s *Service) commit(ctx context.Context, a authz.Actor, st step, do func() error) error {
	if err := s.record(ctx, a, st.action, st.objType, st.objID, OutcomeAllowed); err != nil {
		return err
	}
	return s.mapped(ctx, a, st, do())
}

func (s *Service) mapped(ctx context.Context, a authz.Actor, st step, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotFound):
		return s.deny(ctx, a, st, ErrNotFoundClient)
	case errors.Is(err, ErrDuplicate), errors.Is(err, ErrConflict):
		return s.deny(ctx, a, st, ErrInvalid)
	}
	if _, ok := tasks.IsFieldError(err); ok {
		return s.deny(ctx, a, st, ErrInvalid)
	}
	return s.fail(ctx, a, st)
}

func newID() (string, error) {
	id, err := ids.NewUUID()
	if err != nil {
		return "", ErrInternal
	}
	return id, nil
}
