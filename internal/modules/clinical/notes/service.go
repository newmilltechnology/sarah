package notes

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/phiguard"
)

// Audit labels. Ids only: a note's text, date or kind never enters the
// chain.
const (
	AuditWrite      = "client_note.write"
	AuditRead       = "client_note.read"
	ObjectNote      = "client_note"
	ObjectClient    = "customers"
	OutcomeAllowed  = "allowed"
	OutcomeDenied   = "denied"
	OutcomeError    = "error"
	OutcomeNotFound = "not_found"
	auditSource     = "notes"
)

// Errors a caller sees: codes only.
var (
	// ErrForbidden is returned when the core decision refuses the actor.
	// Nothing is read or saved.
	ErrForbidden = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	// ErrBadNote is returned for a note that fails Check, or an addendum to
	// a note the client does not have.
	ErrBadNote = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	// ErrInternal is returned when a store or the audit chain fails.
	ErrInternal = &phiguard.ClientError{Code: phiguard.ErrInternal}
)

// Policies supplies each clinic's policy: switches and care team.
type Policies interface {
	Policy(ctx context.Context, tenantID string) (authz.Policy, error)
}

// Service writes and reads notes behind the core decision, auditing every
// call.
type Service struct {
	store    Store
	policies Policies
	writer   *audit.Writer
	clock    func() time.Time
	rules    RuleSource
	clients  Customers
}

// Customers confirms a customer id before a note is written: since 18003
// client_notes holds no foreign key to the customers module's table, so the
// check is the customers module's own (custapi.Reader.Exists), as the actor.
type Customers interface {
	Exists(ctx context.Context, tenantID string, actor authz.Actor, customerID string) error
}

// WithCustomers sets the customer check every write runs and returns s. The
// server always sets it; a Service without it writes no note at all.
func (s *Service) WithCustomers(c Customers) *Service {
	s.clients = c
	return s
}

// customerKnown reports whether clientID is a customer the actor may see.
func (s *Service) customerKnown(ctx context.Context, a authz.Actor, clientID string) bool {
	return s.clients != nil && s.clients.Exists(ctx, a.TenantID, a, clientID) == nil
}

// NewService returns a Service; every argument is required.
func NewService(store Store, policies Policies, writer *audit.Writer, clock func() time.Time) (*Service, error) {
	if store == nil || policies == nil || writer == nil {
		return nil, errors.New("notes: store, policies and audit writer are required")
	}
	if clock == nil {
		clock = time.Now
	}
	return &Service{store: store, policies: policies, writer: writer, clock: clock}, nil
}

func (s *Service) record(ctx context.Context, a authz.Actor, action, objectType, objectID, outcome string) error {
	if a.TenantID == "" {
		return ErrInternal
	}
	if err := s.writer.Record(ctx, audit.Event{
		TenantID: a.TenantID, ActorUserID: a.UserID, Action: action,
		ObjectType: objectType, ObjectID: objectID, Outcome: outcome, Source: auditSource,
	}); err != nil {
		return ErrInternal
	}
	return nil
}

// decide runs the core decision for a P2 record of clientID.
func (s *Service) decide(ctx context.Context, a authz.Actor, act authz.Action, objectID, clientID string) (bool, error) {
	if a.TenantID == "" || !ids.IsUUID(clientID) {
		return false, nil
	}
	p, err := s.policies.Policy(ctx, a.TenantID)
	if err != nil {
		return false, err
	}
	d := p.Decide(a, act, authz.Object{TenantID: a.TenantID, Type: ObjectNote, ID: objectID, ClientRef: clientID}, phiguard.P2)
	return d.Allowed, nil
}

// Write saves a new note by the actor in clientID's chart: a session note,
// or an addendum to amendsNoteID. Only a clinician on the client's care team
// may write (the core's P2 rule). The allowed write is audited first; if
// that record cannot be written nothing is saved. A refusal is audited as
// denied, a bad note as denied, a store failure as error.
func (s *Service) Write(ctx context.Context, a authz.Actor, clientID, kind, amendsNoteID string, sessionDate time.Time, body string) (Note, error) {
	noteID, err := ids.NewUUID()
	if err != nil {
		return Note{}, ErrInternal
	}
	allowed, err := s.decide(ctx, a, authz.ActionWrite, noteID, clientID)
	if err != nil {
		_ = s.record(ctx, a, AuditWrite, ObjectNote, noteID, OutcomeError)
		return Note{}, ErrInternal
	}
	if !allowed {
		if aerr := s.record(ctx, a, AuditWrite, ObjectNote, noteID, OutcomeDenied); aerr != nil {
			return Note{}, errors.Join(ErrForbidden, aerr)
		}
		return Note{}, ErrForbidden
	}
	rules, err := s.rulesFor(ctx, a.TenantID)
	if err != nil {
		_ = s.record(ctx, a, AuditWrite, ObjectNote, noteID, OutcomeError)
		return Note{}, ErrInternal
	}
	if !rules.allows(FormatFree) || rules.RequireAppointment {
		_ = s.record(ctx, a, AuditWrite, ObjectNote, noteID, OutcomeDenied)
		return Note{}, ErrBadNote
	}
	if !s.customerKnown(ctx, a, clientID) {
		_ = s.record(ctx, a, AuditWrite, ObjectNote, noteID, OutcomeDenied)
		return Note{}, ErrBadNote
	}
	if kind == KindAddendum && !s.amendsSigned(ctx, a.TenantID, clientID, amendsNoteID) {
		_ = s.record(ctx, a, AuditWrite, ObjectNote, noteID, OutcomeDenied)
		return Note{}, ErrBadNote
	}
	n, err := Check(Note{
		ID: noteID, TenantID: a.TenantID, ClientID: clientID, AuthorUserID: a.UserID,
		Kind: kind, AmendsNoteID: amendsNoteID, SessionDate: sessionDate, Body: body,
		CreatedAt: s.clock(), Synthetic: true,
	})
	if err != nil {
		_ = s.record(ctx, a, AuditWrite, ObjectNote, noteID, OutcomeDenied)
		return Note{}, ErrBadNote
	}
	if err := s.record(ctx, a, AuditWrite, ObjectNote, noteID, OutcomeAllowed); err != nil {
		return Note{}, err
	}
	if err := s.store.Insert(ctx, n); err != nil {
		_ = s.record(ctx, a, AuditWrite, ObjectNote, noteID, OutcomeError)
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalid) {
			return Note{}, ErrBadNote
		}
		return Note{}, ErrInternal
	}
	return n, nil
}

// List returns clientID's notes, oldest first, to an actor the core's P2
// rule lets read them: a clinician on the care team or an admin. Every call
// is audited (client_note.read on the client); a view that cannot be
// audited returns nothing.
func (s *Service) List(ctx context.Context, a authz.Actor, clientID string) ([]Note, error) {
	allowed, err := s.decide(ctx, a, authz.ActionRead, clientID, clientID)
	if err != nil {
		_ = s.record(ctx, a, AuditRead, ObjectClient, clientID, OutcomeError)
		return nil, ErrInternal
	}
	if !allowed {
		if aerr := s.record(ctx, a, AuditRead, ObjectClient, clientID, OutcomeDenied); aerr != nil {
			return nil, errors.Join(ErrForbidden, aerr)
		}
		return nil, ErrForbidden
	}
	list, err := s.store.ListForClient(ctx, a.TenantID, clientID)
	if err != nil {
		_ = s.record(ctx, a, AuditRead, ObjectClient, clientID, OutcomeError)
		return nil, ErrInternal
	}
	if err := s.record(ctx, a, AuditRead, ObjectClient, clientID, OutcomeAllowed); err != nil {
		return nil, err
	}
	out := list[:0:0]
	for _, n := range list {
		if n.Status == StatusDraft && n.AuthorUserID != a.UserID {
			continue
		}
		out = append(out, n)
	}
	return out, nil
}
