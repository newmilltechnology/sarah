package schedsvc

import (
	"context"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/access"
	"newmill-platform/internal/phiguard"
)

// auditActionList is the one event a List call writes. Its ObjectID is the
// clinician asked about, or "all" for the whole clinic: never a client.
const auditActionList = "scheduling.appointment.list"

// ListAll is the clinician argument of List that asks for every clinician.
const ListAll = ""

// MaxListSpan is the longest range one List call may ask for.
const MaxListSpan = 31 * 24 * time.Hour

// List returns the appointments overlapping [from, to) the actor may view,
// for one clinician or, with ListAll, the whole clinic, and the busy blocks
// of the ones a clinician may not view (access.ViewFor). The core's P1 read
// decision runs first. One audit event is written per call, allowed or
// refused.
func (s *Service) List(ctx context.Context, actor authz.Actor, staffID string, from, to time.Time) ([]scheduling.Appointment, []access.BusyBlock, error) {
	object := staffID
	if object == ListAll {
		object = "all"
	}
	if actor.TenantID == "" {
		return nil, nil, ErrNotFound
	}
	if !to.After(from) || to.Sub(from) > MaxListSpan {
		return nil, nil, s.refused(ctx, actor, object, auditActionList, outcomeDenied, ErrInvalid)
	}
	policy, err := s.policies.Policy(ctx, actor.TenantID)
	if err != nil {
		return nil, nil, s.internalFailure(ctx, actor, object, auditActionList)
	}
	obj := authz.Object{TenantID: actor.TenantID, Type: auditObjectType, ID: object}
	// A clinician's P1 read of a list names no client, so the core refuses
	// it as it refuses a shell in loadAuthorized; that one refusal is left to
	// access.ViewFor, which shows a clinician only their own appointments in
	// full and the rest as busy blocks.
	d := decide(policy, actor, authz.ActionRead, obj, phiguard.P1)
	deferredClinician := actor.Role == authz.RoleClinician && d.Reason == authz.ReasonDenied
	if !d.Allowed && !deferredClinician {
		return nil, nil, s.refused(ctx, actor, object, auditActionList, outcomeDenied, ErrNotFound)
	}
	appts, err := s.store.ListForStaff(ctx, actor.TenantID, staffID, from, to)
	if err != nil {
		return nil, nil, s.internalFailure(ctx, actor, object, auditActionList)
	}
	var also func(scheduling.Appointment) bool
	if s.layer != nil {
		also = func(a scheduling.Appointment) bool { return s.layer.Allows(actor, access.View, a) }
	}
	full, busy := access.ViewForWith(actor, appts, also)
	if err := s.auditOne(ctx, actor, object, auditActionList, outcomeAllowed); err != nil {
		return nil, nil, err
	}
	return full, busy, nil
}
