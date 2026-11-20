package careteam

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
)

// Audit actions, object type and outcomes the Service records. Ids and
// labels only.
const (
	AuditAdd     = "care_team.add"
	AuditEnd     = "care_team.end"
	AuditView    = "care_team.view"
	AuditRefused = "care_team.refused"
	ObjectType   = "care_team"

	OutcomeAllowed = "allowed"
	OutcomeDenied  = "denied"
	OutcomeError   = "error"

	// PendingObjectID is the ObjectID of the care_team.view record a
	// Pending call writes.
	PendingObjectID = "pending"
)

var (
	// ErrForbidden is returned when the actor may not manage the care team:
	// only an enabled admin of the clinic who has passed MFA may. Nothing
	// changes.
	ErrForbidden = errors.New("careteam: actor may not manage the care team")
	// ErrAudit is returned when an audit record could not be written
	// straight to the chain: a refusal's or a view's. A view that cannot be
	// audited returns nothing. Add and End save their record with the
	// change instead, so they do not wait on the chain.
	ErrAudit = errors.New("careteam: audit record not written")
)

// Service manages care-team memberships for an actor, auditing every Add and
// End, allowed or refused. Allowed changes are saved with their record
// through the store's outbox; refusals and views are written straight to
// the chain.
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

// event builds the record of a change the actor is allowed to make, stamped
// at at.
func (s *Service) event(a authz.Actor, action, objectID string, at time.Time) audit.Event {
	return audit.Event{
		TenantID:    a.TenantID,
		ActorUserID: a.UserID,
		Action:      action,
		ObjectType:  ObjectType,
		ObjectID:    objectID,
		Outcome:     OutcomeAllowed,
		Source:      s.source,
		At:          at,
	}
}

// Add puts clinicianID on clientRef's care team in the actor's clinic,
// starting now. The membership and its care_team.add record (outcome
// allowed, on the new member id) are saved together in one transaction
// (Nicky, 2026-11-19: no access change without its record); the membership
// is pending, and grants nothing, until a relay has moved the record into
// the chain. When the store refuses, nothing is saved and a care_team.add
// record with outcome error is written straight to the chain, best effort.
// A refused actor gets ErrForbidden, audited as care_team.refused with the
// clinician id.
func (s *Service) Add(ctx context.Context, a authz.Actor, clinicianID, clientRef string) (Member, error) {
	if !mayManage(a) {
		if err := s.record(ctx, a, AuditRefused, clinicianID, OutcomeDenied); err != nil {
			return Member{}, errors.Join(ErrForbidden, err)
		}
		return Member{}, ErrForbidden
	}
	memberID, err := ids.NewUUID()
	if err != nil {
		return Member{}, err
	}
	at := stamp(s.clock())
	m, err := s.store.Add(ctx, memberID, a.TenantID, clinicianID, clientRef, at, s.event(a, AuditAdd, memberID, at))
	if err != nil {
		_ = s.record(ctx, a, AuditAdd, memberID, OutcomeError)
		return Member{}, err
	}
	return m, nil
}

// End ends membership memberID in the actor's clinic, now. The end takes
// effect at once, so access stops at once; its care_team.end record (outcome
// allowed, on the member id) is saved in the same transaction and waits for
// the relay. When the store refuses, nothing is saved and a record with
// outcome error is written straight to the chain, best effort. A refused
// actor gets ErrForbidden, audited as care_team.refused with the member id.
func (s *Service) End(ctx context.Context, a authz.Actor, memberID string) error {
	if !mayManage(a) {
		if err := s.record(ctx, a, AuditRefused, memberID, OutcomeDenied); err != nil {
			return errors.Join(ErrForbidden, err)
		}
		return ErrForbidden
	}
	at := stamp(s.clock())
	if err := s.store.End(ctx, a.TenantID, memberID, at, s.event(a, AuditEnd, memberID, at)); err != nil {
		_ = s.record(ctx, a, AuditEnd, memberID, OutcomeError)
		return err
	}
	return nil
}

// mayView is who may see a client's care team (Nicky, 2026-11-19): an
// enabled admin, front desk or clinician of the clinic who has passed MFA. A
// clinician may see it only while on that client's team; ListActiveForClient
// checks that against the list itself.
func mayView(a authz.Actor) bool {
	if a.Disabled || !a.MFAVerified || a.UserID == "" || a.TenantID == "" {
		return false
	}
	switch a.Role {
	case authz.RoleAdmin, authz.RoleFrontDesk, authz.RoleClinician:
		return true
	}
	return false
}

// ListActiveForClient returns clientRef's memberships in the actor's clinic
// that have not ended, pending ones included (ActivatedAt nil). Admins and
// front desk may see any client's team; a clinician only a team they are on
// (a pending membership counts, since it is shown, not used for access);
// all after MFA. Every view is audited: care_team.view (allowed, or error
// when the store fails) or care_team.refused, with the client id as
// ObjectID. A refused actor gets ErrForbidden and sees nothing. When the
// view cannot be audited, nothing is returned.
func (s *Service) ListActiveForClient(ctx context.Context, a authz.Actor, clientRef string) ([]Member, error) {
	refuse := func() ([]Member, error) {
		if err := s.record(ctx, a, AuditRefused, clientRef, OutcomeDenied); err != nil {
			return nil, errors.Join(ErrForbidden, err)
		}
		return nil, ErrForbidden
	}
	if !mayView(a) {
		return refuse()
	}
	list, err := s.store.ListActiveForClient(ctx, a.TenantID, clientRef)
	if err != nil {
		if aerr := s.record(ctx, a, AuditView, clientRef, OutcomeError); aerr != nil {
			return nil, errors.Join(err, aerr)
		}
		return nil, err
	}
	if a.Role == authz.RoleClinician && !hasClinician(list, a.UserID) {
		return refuse()
	}
	if err := s.record(ctx, a, AuditView, clientRef, OutcomeAllowed); err != nil {
		return nil, err
	}
	return list, nil
}

// Pending returns the actor's clinic's care-team changes not yet in the
// audit chain: pending additions, and ended memberships whose end record is
// still waiting, so a screen can show an alert until they land. The rule is
// mayView's (admin, front desk or clinician after MFA) without the on-team
// check. Audited as care_team.view (or care_team.refused) with ObjectID
// "pending". When the view cannot be audited, nothing is returned.
func (s *Service) Pending(ctx context.Context, a authz.Actor) ([]Member, error) {
	if !mayView(a) {
		if err := s.record(ctx, a, AuditRefused, PendingObjectID, OutcomeDenied); err != nil {
			return nil, errors.Join(ErrForbidden, err)
		}
		return nil, ErrForbidden
	}
	list, err := s.store.PendingForTenant(ctx, a.TenantID)
	if err != nil {
		if aerr := s.record(ctx, a, AuditView, PendingObjectID, OutcomeError); aerr != nil {
			return nil, errors.Join(err, aerr)
		}
		return nil, err
	}
	if err := s.record(ctx, a, AuditView, PendingObjectID, OutcomeAllowed); err != nil {
		return nil, err
	}
	return list, nil
}

// hasClinician reports whether clinicianID holds one of the memberships.
func hasClinician(list []Member, clinicianID string) bool {
	for _, m := range list {
		if m.ClinicianID == clinicianID {
			return true
		}
	}
	return false
}
