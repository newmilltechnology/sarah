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
)

var (
	// ErrForbidden is returned when the actor may not manage the care team:
	// only an enabled admin of the clinic who has passed MFA may. Nothing
	// changes.
	ErrForbidden = errors.New("careteam: actor may not manage the care team")
	// ErrAudit is returned when an audit record could not be written. Add,
	// End and ListActiveForClient write their record first, so when it fails
	// nothing has changed and nothing is returned.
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
// starting now. The change is audited before it is made (Nicky, 2026-11-19:
// no access change without its record): care_team.add, outcome allowed, on
// the new member id. If that record cannot be written, nothing changes and
// the error is ErrAudit. If the store then refuses the change, a second
// record, outcome error, follows on the same id. A refused actor gets
// ErrForbidden, audited as care_team.refused with the clinician id.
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
	if err := s.record(ctx, a, AuditAdd, memberID, OutcomeAllowed); err != nil {
		return Member{}, err
	}
	m, err := s.store.Add(ctx, memberID, a.TenantID, clinicianID, clientRef, s.clock())
	if err != nil {
		if aerr := s.record(ctx, a, AuditAdd, memberID, OutcomeError); aerr != nil {
			return Member{}, errors.Join(err, aerr)
		}
		return Member{}, err
	}
	return m, nil
}

// End ends membership memberID in the actor's clinic, now. Like Add, the
// change is audited first (care_team.end, outcome allowed, on the member id);
// if that record cannot be written, nothing changes and the error is
// ErrAudit; if the store then refuses, a record with outcome error follows.
// A refused actor gets ErrForbidden, audited as care_team.refused with the
// member id.
func (s *Service) End(ctx context.Context, a authz.Actor, memberID string) error {
	if !mayManage(a) {
		if err := s.record(ctx, a, AuditRefused, memberID, OutcomeDenied); err != nil {
			return errors.Join(ErrForbidden, err)
		}
		return ErrForbidden
	}
	if err := s.record(ctx, a, AuditEnd, memberID, OutcomeAllowed); err != nil {
		return err
	}
	if err := s.store.End(ctx, a.TenantID, memberID, s.clock()); err != nil {
		if aerr := s.record(ctx, a, AuditEnd, memberID, OutcomeError); aerr != nil {
			return errors.Join(err, aerr)
		}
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

// ListActiveForClient returns clientRef's active memberships in the actor's
// clinic. Admins and front desk may see any client's team; a clinician only
// a team they are on; all after MFA. Every view is audited: care_team.view
// (allowed, or error when the store fails) or care_team.refused, with the
// client id as ObjectID. A refused actor gets ErrForbidden and sees nothing.
// When the view cannot be audited, nothing is returned.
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

// hasClinician reports whether clinicianID holds one of the memberships.
func hasClinician(list []Member, clinicianID string) bool {
	for _, m := range list {
		if m.ClinicianID == clinicianID {
			return true
		}
	}
	return false
}
