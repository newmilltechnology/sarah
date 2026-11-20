package psynotes

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/phiguard"
)

// Audit labels. Ids only: a note's text, date, kind or appointment never
// enters the chain.
const (
	AuditWrite      = "psychotherapy_note.write"
	AuditRead       = "psychotherapy_note.read"
	ObjectNote      = "psychotherapy_note"
	ObjectClient    = "client_record"
	OutcomeAllowed  = "allowed"
	OutcomeDenied   = "denied"
	OutcomeError    = "error"
	OutcomeNotFound = "not_found"
	auditSource     = "psynotes"
)

// Errors a caller sees: codes only.
var (
	// ErrForbidden is returned when the core decision refuses the actor.
	ErrForbidden = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	// ErrDisabled is returned when the clinic has psychotherapy notes off.
	// It carries the same code as ErrForbidden, so a caller cannot tell
	// "off" from "not yours".
	ErrDisabled = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	// ErrBadNote is returned for a note that fails Check, or an addendum to
	// a note that is not the author's own.
	ErrBadNote = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	// ErrInternal is returned when a store or the audit chain fails.
	ErrInternal = &phiguard.ClientError{Code: phiguard.ErrInternal}
)

// Policies supplies each clinic's policy: switches and care team.
type Policies interface {
	Policy(ctx context.Context, tenantID string) (authz.Policy, error)
}

// Enabled reports the clinic's psychotherapy_notes setting.
type Enabled interface {
	PsychotherapyNotesEnabled(ctx context.Context, tenantID string) (bool, error)
}

// Service writes and reads psychotherapy notes behind the core decision,
// auditing every call. It never logs.
type Service struct {
	store    Store
	policies Policies
	enabled  Enabled
	writer   *audit.Writer
	clock    func() time.Time
}

// NewService returns a Service. store, policies and writer are required; a
// nil enabled means the clinic has psychotherapy notes on; a nil clock is
// time.Now.
func NewService(store Store, policies Policies, enabled Enabled, writer *audit.Writer, clock func() time.Time) (*Service, error) {
	if store == nil || policies == nil || writer == nil {
		return nil, errors.New("psynotes: store, policies and audit writer are required")
	}
	if clock == nil {
		clock = time.Now
	}
	return &Service{store: store, policies: policies, enabled: enabled, writer: writer, clock: clock}, nil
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

// refuse audits a refusal and returns want, joined with the audit failure
// if the refusal could not be recorded.
func (s *Service) refuse(ctx context.Context, a authz.Actor, action, objectType, objectID string, want error) error {
	if aerr := s.record(ctx, a, action, objectType, objectID, OutcomeDenied); aerr != nil {
		return errors.Join(want, aerr)
	}
	return want
}

func (s *Service) isEnabled(ctx context.Context, tenantID string) (bool, error) {
	if s.enabled == nil {
		return true, nil
	}
	return s.enabled.PsychotherapyNotesEnabled(ctx, tenantID)
}

// decide runs the core decision for a P3 record of clientID. authorUserID is
// empty for a new note and the actor's own id for a read.
func (s *Service) decide(ctx context.Context, a authz.Actor, act authz.Action, objectID, clientID, authorUserID string) (bool, error) {
	if a.TenantID == "" || !ids.IsUUID(clientID) {
		return false, nil
	}
	p, err := s.policies.Policy(ctx, a.TenantID)
	if err != nil {
		return false, err
	}
	d := p.Decide(a, act, authz.Object{
		TenantID: a.TenantID, Type: ObjectNote, ID: objectID, ClientRef: clientID, AuthorUserID: authorUserID,
	}, phiguard.P3)
	return d.Allowed, nil
}

// Write saves a new psychotherapy note by the actor about clientID: a note,
// or an addendum to the actor's own amendsNoteID. Only a clinician on the
// client's care team may write. The allowed write is audited first; if that
// record cannot be written nothing is saved.
func (s *Service) Write(ctx context.Context, a authz.Actor, clientID, kind, amendsNoteID, appointmentID string, sessionDate time.Time, body string) (Note, error) {
	noteID, err := ids.NewUUID()
	if err != nil {
		return Note{}, ErrInternal
	}
	on, err := s.isEnabled(ctx, a.TenantID)
	if err != nil {
		_ = s.record(ctx, a, AuditWrite, ObjectNote, noteID, OutcomeError)
		return Note{}, ErrInternal
	}
	if !on {
		return Note{}, s.refuse(ctx, a, AuditWrite, ObjectNote, noteID, ErrDisabled)
	}
	allowed, err := s.decide(ctx, a, authz.ActionWrite, noteID, clientID, "")
	if err != nil {
		_ = s.record(ctx, a, AuditWrite, ObjectNote, noteID, OutcomeError)
		return Note{}, ErrInternal
	}
	if !allowed {
		return Note{}, s.refuse(ctx, a, AuditWrite, ObjectNote, noteID, ErrForbidden)
	}
	n, err := Check(Note{
		ID: noteID, TenantID: a.TenantID, ClientID: clientID, AuthorUserID: a.UserID,
		Kind: kind, AmendsNoteID: amendsNoteID, AppointmentID: appointmentID,
		SessionDate: sessionDate, Body: body, CreatedAt: s.clock(), Synthetic: true,
	})
	if err != nil {
		return Note{}, s.refuse(ctx, a, AuditWrite, ObjectNote, noteID, ErrBadNote)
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

// List returns the actor's own psychotherapy notes about clientID, oldest
// first. Nobody ever sees another clinician's. Every call is audited
// (psychotherapy_note.read on the client); a view that cannot be audited
// returns nothing.
func (s *Service) List(ctx context.Context, a authz.Actor, clientID string) ([]Note, error) {
	on, err := s.isEnabled(ctx, a.TenantID)
	if err != nil {
		_ = s.record(ctx, a, AuditRead, ObjectClient, clientID, OutcomeError)
		return nil, ErrInternal
	}
	if !on {
		return nil, s.refuse(ctx, a, AuditRead, ObjectClient, clientID, ErrDisabled)
	}
	allowed, err := s.decide(ctx, a, authz.ActionRead, clientID, clientID, a.UserID)
	if err != nil {
		_ = s.record(ctx, a, AuditRead, ObjectClient, clientID, OutcomeError)
		return nil, ErrInternal
	}
	if !allowed {
		return nil, s.refuse(ctx, a, AuditRead, ObjectClient, clientID, ErrForbidden)
	}
	list, err := s.store.ListForAuthor(ctx, a.TenantID, clientID, a.UserID)
	if err != nil {
		_ = s.record(ctx, a, AuditRead, ObjectClient, clientID, OutcomeError)
		return nil, ErrInternal
	}
	if err := s.record(ctx, a, AuditRead, ObjectClient, clientID, OutcomeAllowed); err != nil {
		return nil, err
	}
	return list, nil
}
