package notes

import (
	"context"
	"errors"
	"slices"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
)

// Audit actions for drafts. Ids only, as for every note action.
const (
	AuditDraft   = "client_note.draft"
	AuditUpdate  = "client_note.update"
	AuditSign    = "client_note.sign"
	AuditDiscard = "client_note.discard"
)

// Rules is a clinic's note rules, from its Progress Notes settings.
type Rules struct {
	// Formats lists the formats clinicians may use. Empty means all.
	Formats []string
	// RequireAppointment refuses signing a note with no appointment.
	RequireAppointment bool
	// AllowDraftDiscard lets an author discard their own draft.
	AllowDraftDiscard bool
}

// DefaultRules is every format, no appointment needed, discard allowed.
func DefaultRules() Rules {
	return Rules{Formats: Formats(), AllowDraftDiscard: true}
}

func (r Rules) allows(format string) bool {
	return len(r.Formats) == 0 || slices.Contains(r.Formats, format)
}

// RuleSource supplies each clinic's Rules.
type RuleSource interface {
	NoteRules(ctx context.Context, tenantID string) (Rules, error)
}

// WithRules returns s using src for each clinic's Rules. Without a source a
// Service uses DefaultRules.
func (s *Service) WithRules(src RuleSource) *Service {
	c := *s
	c.rules = src
	return &c
}

func (s *Service) rulesFor(ctx context.Context, tenantID string) (Rules, error) {
	if s.rules == nil {
		return DefaultRules(), nil
	}
	return s.rules.NoteRules(ctx, tenantID)
}

// amendsSigned reports whether noteID is a signed note of clientID. With a
// store that keeps no drafts every note is signed.
func (s *Service) amendsSigned(ctx context.Context, tenantID, clientID, noteID string) bool {
	ds, ok := s.store.(DraftStore)
	if !ok {
		return true
	}
	n, err := ds.Get(ctx, tenantID, clientID, noteID)
	return err == nil && n.Status == StatusSigned
}

// begin runs the checks every draft call starts with: the store keeps
// drafts, the core decision (P2, write) allows the actor on clientID, and
// the clinic's rules load. A refusal or failure is audited under action on
// objectID and returned.
func (s *Service) begin(ctx context.Context, a authz.Actor, action, objectID, clientID string) (DraftStore, Rules, error) {
	ds, ok := s.store.(DraftStore)
	if !ok {
		_ = s.record(ctx, a, action, ObjectNote, objectID, OutcomeError)
		return nil, Rules{}, ErrInternal
	}
	allowed, err := s.decide(ctx, a, authz.ActionWrite, objectID, clientID)
	if err != nil {
		_ = s.record(ctx, a, action, ObjectNote, objectID, OutcomeError)
		return nil, Rules{}, ErrInternal
	}
	if !allowed {
		if aerr := s.record(ctx, a, action, ObjectNote, objectID, OutcomeDenied); aerr != nil {
			return nil, Rules{}, errors.Join(ErrForbidden, aerr)
		}
		return nil, Rules{}, ErrForbidden
	}
	if !s.customerKnown(ctx, a, clientID) {
		_ = s.record(ctx, a, action, ObjectNote, objectID, OutcomeDenied)
		return nil, Rules{}, ErrBadNote
	}
	rules, err := s.rulesFor(ctx, a.TenantID)
	if err != nil {
		_ = s.record(ctx, a, action, ObjectNote, objectID, OutcomeError)
		return nil, Rules{}, ErrInternal
	}
	return ds, rules, nil
}

// ownDraft loads noteID and checks it is the actor's draft. Not the actor's
// is ErrForbidden; signed is ErrBadNote; missing is ErrBadNote. A refusal is
// audited under action.
func (s *Service) ownDraft(ctx context.Context, ds DraftStore, a authz.Actor, action, clientID, noteID string) (Note, error) {
	n, err := ds.Get(ctx, a.TenantID, clientID, noteID)
	switch {
	case err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrInvalid):
		_ = s.record(ctx, a, action, ObjectNote, noteID, OutcomeError)
		return Note{}, ErrInternal
	case err != nil:
		_ = s.record(ctx, a, action, ObjectNote, noteID, OutcomeDenied)
		return Note{}, ErrBadNote
	case n.AuthorUserID != a.UserID:
		_ = s.record(ctx, a, action, ObjectNote, noteID, OutcomeDenied)
		return Note{}, ErrForbidden
	case n.Status != StatusDraft:
		_ = s.record(ctx, a, action, ObjectNote, noteID, OutcomeDenied)
		return Note{}, ErrBadNote
	}
	return n, nil
}

// storeErr records a store failure after an allowed record and maps it.
func (s *Service) storeErr(ctx context.Context, a authz.Actor, action, noteID string, err error) error {
	_ = s.record(ctx, a, action, ObjectNote, noteID, OutcomeError)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalid) || errors.Is(err, ErrSigned) {
		return ErrBadNote
	}
	return ErrInternal
}

// SaveDraft saves a new draft by the actor in clientID's chart: a session
// note, or an addendum to a signed note. Only a clinician on the client's
// care team may (the core's P2 write rule). The format must be one the
// clinic allows.
func (s *Service) SaveDraft(ctx context.Context, a authz.Actor, clientID, kind, amendsNoteID, format, appointmentID string, sessionDate time.Time, body string) (Note, error) {
	noteID, err := ids.NewUUID()
	if err != nil {
		return Note{}, ErrInternal
	}
	ds, rules, err := s.begin(ctx, a, AuditDraft, noteID, clientID)
	if err != nil {
		return Note{}, err
	}
	if format == "" {
		format = FormatFree
	}
	n, cerr := Check(Note{
		ID: noteID, TenantID: a.TenantID, ClientID: clientID, AuthorUserID: a.UserID,
		Kind: kind, AmendsNoteID: amendsNoteID, SessionDate: sessionDate, Body: body,
		CreatedAt: s.clock(), Synthetic: true, Status: StatusDraft, Format: format, AppointmentID: appointmentID,
	})
	if cerr != nil || !rules.allows(format) || (kind == KindAddendum && !s.amendsSigned(ctx, a.TenantID, clientID, amendsNoteID)) {
		_ = s.record(ctx, a, AuditDraft, ObjectNote, noteID, OutcomeDenied)
		return Note{}, ErrBadNote
	}
	if err := s.record(ctx, a, AuditDraft, ObjectNote, noteID, OutcomeAllowed); err != nil {
		return Note{}, err
	}
	if err := ds.Insert(ctx, n); err != nil {
		return Note{}, s.storeErr(ctx, a, AuditDraft, noteID, err)
	}
	return n, nil
}

// UpdateDraft changes the actor's own draft: its format, appointment,
// session date and text.
func (s *Service) UpdateDraft(ctx context.Context, a authz.Actor, clientID, noteID, format, appointmentID string, sessionDate time.Time, body string) (Note, error) {
	ds, rules, err := s.begin(ctx, a, AuditUpdate, noteID, clientID)
	if err != nil {
		return Note{}, err
	}
	have, err := s.ownDraft(ctx, ds, a, AuditUpdate, clientID, noteID)
	if err != nil {
		return Note{}, err
	}
	if format == "" {
		format = FormatFree
	}
	have.Format, have.AppointmentID, have.SessionDate, have.Body, have.UpdatedAt = format, appointmentID, sessionDate, body, s.clock()
	n, cerr := Check(have)
	if cerr != nil || !rules.allows(format) {
		_ = s.record(ctx, a, AuditUpdate, ObjectNote, noteID, OutcomeDenied)
		return Note{}, ErrBadNote
	}
	if err := s.record(ctx, a, AuditUpdate, ObjectNote, noteID, OutcomeAllowed); err != nil {
		return Note{}, err
	}
	if err := ds.UpdateDraft(ctx, n); err != nil {
		return Note{}, s.storeErr(ctx, a, AuditUpdate, noteID, err)
	}
	return n, nil
}

// Sign makes the actor's own draft final. A clinic that requires an
// appointment refuses a draft with none.
func (s *Service) Sign(ctx context.Context, a authz.Actor, clientID, noteID string) (Note, error) {
	ds, rules, err := s.begin(ctx, a, AuditSign, noteID, clientID)
	if err != nil {
		return Note{}, err
	}
	have, err := s.ownDraft(ctx, ds, a, AuditSign, clientID, noteID)
	if err != nil {
		return Note{}, err
	}
	if (rules.RequireAppointment && have.AppointmentID == "") || !rules.allows(have.Format) {
		_ = s.record(ctx, a, AuditSign, ObjectNote, noteID, OutcomeDenied)
		return Note{}, ErrBadNote
	}
	if err := s.record(ctx, a, AuditSign, ObjectNote, noteID, OutcomeAllowed); err != nil {
		return Note{}, err
	}
	at := s.clock().UTC().Truncate(time.Microsecond)
	if err := ds.SignDraft(ctx, a.TenantID, clientID, noteID, a.UserID, at); err != nil {
		return Note{}, s.storeErr(ctx, a, AuditSign, noteID, err)
	}
	have.Status, have.SignedAt = StatusSigned, at
	return have, nil
}

// Discard removes the actor's own unsigned draft, when the clinic allows it.
func (s *Service) Discard(ctx context.Context, a authz.Actor, clientID, noteID string) error {
	ds, rules, err := s.begin(ctx, a, AuditDiscard, noteID, clientID)
	if err != nil {
		return err
	}
	if !rules.AllowDraftDiscard {
		_ = s.record(ctx, a, AuditDiscard, ObjectNote, noteID, OutcomeDenied)
		return ErrForbidden
	}
	if _, err := s.ownDraft(ctx, ds, a, AuditDiscard, clientID, noteID); err != nil {
		return err
	}
	if err := s.record(ctx, a, AuditDiscard, ObjectNote, noteID, OutcomeAllowed); err != nil {
		return err
	}
	if err := ds.DeleteDraft(ctx, a.TenantID, clientID, noteID, a.UserID); err != nil {
		return s.storeErr(ctx, a, AuditDiscard, noteID, err)
	}
	return nil
}
