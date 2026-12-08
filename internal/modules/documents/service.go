package documents

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/uploads"
)

// ObjectDocument is a document's object type in the audit chain.
const ObjectDocument = "document"

// Audit actions. Ids only: no title, name or byte of a file ever enters the
// chain.
const (
	ActionStart  = "documents.start"
	ActionPut    = "documents.put"
	ActionAttach = "documents.attach"
	ActionList   = "documents.list"
	ActionGet    = "documents.get"
	ActionRead   = "documents.read"
	ActionErase  = "documents.erase"
)

// Audit outcomes.
const (
	OutcomeAllowed = "allowed"
	OutcomeDenied  = "denied"
	OutcomeError   = "error"
)

const auditSource = "documents"

// Errors a caller sees: codes only.
var (
	ErrForbidden      error = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	ErrInvalid        error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	ErrNotFoundClient error = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	ErrInternal       error = &phiguard.ClientError{Code: phiguard.ErrInternal}
)

// Deps is what a Service needs. Files may be nil when the service is
// built and set later with SetFiles; until then Start and Put refuse.
type Deps struct {
	Store    Store
	Writer   *audit.Writer
	Owners   *Registry
	Settings SettingsReader // nil reads the defaults
	Files    *uploads.Service
	Clock    func() time.Time // nil is time.Now
}

// Service is the documents module's service.
type Service struct {
	store    Store
	writer   *audit.Writer
	owners   *Registry
	settings SettingsReader
	files    atomic.Pointer[uploads.Service]
	clock    func() time.Time
}

// New returns a Service; Store, Writer and Owners are required.
func New(d Deps) (*Service, error) {
	if d.Store == nil || d.Writer == nil || d.Owners == nil {
		return nil, errors.New("documents: store, audit writer and owners are required")
	}
	s := &Service{store: d.Store, writer: d.Writer, owners: d.Owners, settings: d.Settings, clock: d.Clock}
	if s.clock == nil {
		s.clock = time.Now
	}
	s.SetFiles(d.Files)
	return s, nil
}

// Owners is the registry the build's modules add their owner types to.
func (s *Service) Owners() *Registry { return s.owners }

// SetFiles gives the service the core's upload path; nil is ignored. The
// server sets it once its data folder is known.
func (s *Service) SetFiles(f *uploads.Service) {
	if f != nil {
		s.files.Store(f)
	}
}

func (s *Service) now() time.Time { return s.clock().UTC().Truncate(time.Microsecond) }

func (s *Service) record(ctx context.Context, a authz.Actor, action, objType, objID, outcome string) error {
	if !ids.IsUUID(a.TenantID) {
		return ErrInternal
	}
	actor := a.UserID
	if !ids.IsUUID(actor) {
		actor = ""
	}
	if err := s.writer.Record(ctx, audit.Event{TenantID: a.TenantID, ActorUserID: actor, Action: action,
		ObjectType: objType, ObjectID: objID, Outcome: outcome, Source: auditSource}); err != nil {
		return ErrInternal
	}
	return nil
}

// refuse audits a refusal or failure, best effort, and returns err.
func (s *Service) refuse(ctx context.Context, a authz.Actor, action, objID, outcome string, err error) error {
	_ = s.record(ctx, a, action, ObjectDocument, objID, outcome)
	return err
}

// active reports whether a is a signed-in, enabled, verified staff actor of
// a role the core knows.
func active(a authz.Actor) bool {
	return ids.IsUUID(a.TenantID) && ids.IsUUID(a.UserID) && !a.Disabled && a.MFAVerified && authz.KnownRole(a.Role)
}

// staffWriter reports whether r is a staff role that may add documents:
// the core's three staff roles, and the suite roles (instructor,
// technician, attendant, trainer), for whom the owner's MayWrite, already
// run, is the gate. The property roles may not.
func staffWriter(r authz.Role) bool {
	switch {
	case r == authz.RoleAdmin || r == authz.RoleClinician || r == authz.RoleFrontDesk:
		return true
	case authz.ModuleRole(r) && !authz.PropertyRole(r):
		return true
	}
	return false
}

// ownerFor finds the registered owner of a record and runs its checks for
// act: the record must exist, then the owner's MayRead or MayWrite. An
// unregistered type, a malformed id, a missing record and a refused read
// are not found; a refused write is forbidden. Every refusal is audited.
func (s *Service) ownerFor(ctx context.Context, a authz.Actor, action, objID, ownerType, ownerID string, act authz.Action) (Owner, error) {
	o, ok := s.owners.Owner(ownerType)
	if !ok || !ValidOwnerID(ownerID) {
		return Owner{}, s.refuse(ctx, a, action, objID, OutcomeDenied, ErrNotFoundClient)
	}
	if o.Exists(ctx, a.TenantID, ownerID) != nil {
		return Owner{}, s.refuse(ctx, a, action, objID, OutcomeDenied, ErrNotFoundClient)
	}
	if act == authz.ActionWrite {
		if o.MayWrite(ctx, a, ownerID) != nil {
			return Owner{}, s.refuse(ctx, a, action, objID, OutcomeDenied, ErrForbidden)
		}
		return o, nil
	}
	if o.MayRead(ctx, a, ownerID) != nil {
		return Owner{}, s.refuse(ctx, a, action, objID, OutcomeDenied, ErrNotFoundClient)
	}
	return o, nil
}

// load fetches a document for a step: a malformed id or a missing document
// is not found, audited.
func (s *Service) load(ctx context.Context, a authz.Actor, action, id string) (Document, error) {
	if !ids.IsUUID(id) {
		return Document{}, s.refuse(ctx, a, action, "", OutcomeDenied, ErrNotFoundClient)
	}
	d, err := s.store.Get(ctx, a.TenantID, id)
	if errors.Is(err, ErrNotFound) {
		return Document{}, s.refuse(ctx, a, action, id, OutcomeDenied, ErrNotFoundClient)
	}
	if err != nil {
		return Document{}, s.refuse(ctx, a, action, id, OutcomeError, ErrInternal)
	}
	return d, nil
}

// mapped maps a store error to a client code, auditing it.
func (s *Service) mapped(ctx context.Context, a authz.Actor, action, id string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotFound):
		return s.refuse(ctx, a, action, id, OutcomeDenied, ErrNotFoundClient)
	case errors.Is(err, ErrConflict), errors.Is(err, ErrDuplicate):
		return s.refuse(ctx, a, action, id, OutcomeDenied, ErrInvalid)
	}
	if _, ok := IsFieldError(err); ok {
		return s.refuse(ctx, a, action, id, OutcomeDenied, ErrInvalid)
	}
	return s.refuse(ctx, a, action, id, OutcomeError, ErrInternal)
}

func newID() (string, error) {
	id, err := ids.NewUUID()
	if err != nil {
		return "", ErrInternal
	}
	return id, nil
}
