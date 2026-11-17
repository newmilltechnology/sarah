package careteam

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
)

// Audit actions, object type and outcomes the Service records. Ids and
// labels only.
const (
	AuditAdd     = "care_team.add"
	AuditEnd     = "care_team.end"
	AuditRefused = "care_team.refused"
	ObjectType   = "care_team"

	OutcomeAllowed = "allowed"
	OutcomeDenied  = "denied"
	OutcomeError   = "error"
)

var (
	// ErrForbidden is returned when the actor may not manage the care team:
	// only an enabled admin of the clinic who has passed MFA may. Nothing
	// changes.
	ErrForbidden = errors.New("careteam: actor may not manage the care team")
	// ErrAudit is returned when the audit record of an Add or End could not
	// be written. For an Add or End that the store had already applied, the
	// change stands; the error says its record is missing.
	ErrAudit = errors.New("careteam: audit record not written")
)

// Service manages care-team memberships for an actor, auditing every Add and
// End, allowed or refused.
type Service struct {
	store  Store
	writer *audit.Writer
	source string
	clock  func() time.Time
}

// NewService returns a Service over store that audits with w; source is the
// audit events' Source label.
func NewService(store Store, w *audit.Writer, source string) (*Service, error) {
	if store == nil || w == nil {
		return nil, errors.New("careteam: store and audit writer are required")
	}
	return &Service{store: store, writer: w, source: source, clock: time.Now}, nil
}

// mayManage is the deny-by-default rule: an enabled admin with a user id, in
// a clinic, who has passed MFA.
func mayManage(a authz.Actor) bool {
	return !a.Disabled && a.Role == authz.RoleAdmin && a.MFAVerified &&
		a.UserID != "" && a.TenantID != ""
}

func (s *Service) record(ctx context.Context, a authz.Actor, action, objectID, outcome string) error {
	if a.TenantID == "" {
		// No clinic chain to write to; the refusal itself still stands.
		return ErrAudit
	}
	err := s.writer.Record(ctx, audit.Event{
		TenantID:    a.TenantID,
		ActorUserID: a.UserID,
		Action:      action,
		ObjectType:  ObjectType,
		ObjectID:    objectID,
		Outcome:     outcome,
		Source:      s.source,
	})
	if err != nil {
		return ErrAudit
	}
	return nil
}

// Add puts clinicianID on clientRef's care team in the actor's clinic,
// starting now. A refused actor gets ErrForbidden, audited as
// care_team.refused with the clinician id; a store error is audited as
// care_team.add with outcome error.
func (s *Service) Add(ctx context.Context, a authz.Actor, clinicianID, clientRef string) (Member, error) {
	if !mayManage(a) {
		if err := s.record(ctx, a, AuditRefused, clinicianID, OutcomeDenied); err != nil {
			return Member{}, errors.Join(ErrForbidden, err)
		}
		return Member{}, ErrForbidden
	}
	m, err := s.store.Add(ctx, a.TenantID, clinicianID, clientRef, s.clock())
	if err != nil {
		if aerr := s.record(ctx, a, AuditAdd, clinicianID, OutcomeError); aerr != nil {
			return Member{}, errors.Join(err, aerr)
		}
		return Member{}, err
	}
	if err := s.record(ctx, a, AuditAdd, m.ID, OutcomeAllowed); err != nil {
		return m, err
	}
	return m, nil
}

// End ends membership memberID in the actor's clinic, now. A refused actor
// gets ErrForbidden, audited as care_team.refused with the member id; a store
// error is audited as care_team.end with outcome error.
func (s *Service) End(ctx context.Context, a authz.Actor, memberID string) error {
	if !mayManage(a) {
		if err := s.record(ctx, a, AuditRefused, memberID, OutcomeDenied); err != nil {
			return errors.Join(ErrForbidden, err)
		}
		return ErrForbidden
	}
	if err := s.store.End(ctx, a.TenantID, memberID, s.clock()); err != nil {
		if aerr := s.record(ctx, a, AuditEnd, memberID, OutcomeError); aerr != nil {
			return errors.Join(err, aerr)
		}
		return err
	}
	return s.record(ctx, a, AuditEnd, memberID, OutcomeAllowed)
}

// ListActiveForClient returns clientRef's active memberships in the actor's
// clinic. The same rule as Add and End applies: anyone else gets
// ErrForbidden and sees nothing. Reads are not audited here.
func (s *Service) ListActiveForClient(ctx context.Context, a authz.Actor, clientRef string) ([]Member, error) {
	if !mayManage(a) {
		return nil, ErrForbidden
	}
	return s.store.ListActiveForClient(ctx, a.TenantID, clientRef)
}
