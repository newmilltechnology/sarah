// Package visitsvc is the telehealth visit service: a clinician opens a video
// visit for one of their scheduled appointments, each side joins with a
// single-use link, the clinician admits a waiting client, and either the
// clinician ends the visit or it is cancelled before it starts.
//
// Staff actions go through the core guard (internal/guard) first, as the
// module contract asks, then this module's own rule (only the appointment's
// clinician may open, admit or end its visit), then the store. A client has
// no staff account: the client's link is the credential, checked in constant
// time and marked used in the same step that admits it.
//
// The appointment is read through AppointmentReader, which the server wires
// to the Scheduling module, so this package does not import Scheduling.
//
// No error carries a value: each is a phiguard.ClientError holding a code
// only. Audit events hold ids and the event name only: never a client id, a
// name, an appointment time or a link. Synthetic data only: an appointment
// without Synthetic true is refused.
package visitsvc

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/guard"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/telehealth"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
)

// ObjectType is the object type this service names to the guard and the
// audit chain.
const ObjectType = "telehealth_visit"

const auditSource = "telehealth.visitsvc"

var (
	// ErrMissingDependency means New was given a nil dependency.
	ErrMissingDependency = errors.New("visitsvc: missing dependency")

	// ErrNotFound covers a missing appointment or visit and every hidden
	// refusal, so the service is not an existence oracle.
	ErrNotFound = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	// ErrForbidden is a visible refusal: not this visit's clinician, or
	// video visits are switched off for the clinic.
	ErrForbidden = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	// ErrInvalid is a malformed id, an appointment that is not booked or
	// confirmed, a non-synthetic appointment, or a move the visit's status
	// does not allow.
	ErrInvalid = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	// ErrNotOpenYet means now is outside the appointment's opening window.
	// It carries the invalid code but is a distinct value.
	ErrNotOpenYet = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	// ErrConflict means the appointment already has a live visit. It carries
	// the invalid code but is a distinct value.
	ErrConflict = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	// ErrLinkRefused is every failed join, whatever the reason: unknown,
	// used, expired or malformed link, or a visit that is over.
	ErrLinkRefused = &phiguard.ClientError{Code: phiguard.ErrUnauthenticated}
	// ErrInternal is any failure inside the service.
	ErrInternal = &phiguard.ClientError{Code: phiguard.ErrInternal}
)

// Appointment is what this module needs to know about a scheduled
// appointment. Bookable is true when the appointment is booked or confirmed.
type Appointment struct {
	ID          string
	TenantID    string
	ClinicianID string
	ClientRef   string
	Start, End  time.Time
	Bookable    bool
	Synthetic   bool
}

// AppointmentReader reads one appointment of a tenant. The server wires it
// to the Scheduling module's store.
type AppointmentReader interface {
	Appointment(ctx context.Context, tenantID, apptID string) (Appointment, bool, error)
}

// Opened is the result of Open: the visit and the two links' secrets. The
// secrets are shown once, to be handed to each side; only their hashes are
// stored. Never log an Opened.
type Opened struct {
	Visit           telehealth.Visit
	ClinicianSecret string
	ClientSecret    string
}

// String hides the secrets.
func (o Opened) String() string { return "visitsvc.Opened{" + o.Visit.String() + "}" }

// GoString hides the secrets.
func (o Opened) GoString() string { return o.String() }

// Format hides the secrets under every verb.
func (o Opened) Format(f fmt.State, verb rune) { _, _ = f.Write([]byte(o.String())) }

// Joined is the result of Join: the visit and which side joined.
type Joined struct {
	Visit telehealth.Visit
	Role  telehealth.Role
}

// Service runs telehealth visits.
type Service struct {
	store    Store
	appts    AppointmentReader
	guard    *guard.Guard
	writer   *audit.Writer
	settings *settings.Settings
	provider telehealth.Provider
	clock    func() time.Time
}

// New returns a Service. Every argument is required.
func New(store Store, appts AppointmentReader, g *guard.Guard, w *audit.Writer, s *settings.Settings, p telehealth.Provider, clock func() time.Time) (*Service, error) {
	if store == nil || appts == nil || g == nil || w == nil || s == nil || p == nil || clock == nil {
		return nil, ErrMissingDependency
	}
	return &Service{store: store, appts: appts, guard: g, writer: w, settings: s, provider: p, clock: clock}, nil
}

func (s *Service) now() time.Time { return s.clock().UTC().Truncate(time.Microsecond) }

func (s *Service) record(ctx context.Context, tenantID, actorUserID, action, visitID, outcome string) error {
	return s.writer.Record(ctx, audit.Event{
		TenantID:    tenantID,
		ActorUserID: actorUserID,
		Action:      action,
		ObjectType:  ObjectType,
		ObjectID:    visitID,
		Outcome:     outcome,
		Source:      auditSource,
		At:          s.now(),
	})
}

// staff runs the checks every staff action shares: the appointment exists,
// the core guard allows a P1 write on it (a refusal reads as not found), and
// the actor is the appointment's clinician.
func (s *Service) staff(ctx context.Context, a authz.Actor, apptID string) (Appointment, error) {
	obj := authz.Object{TenantID: a.TenantID, Type: ObjectType, ID: apptID}
	appt, ok, err := s.appts.Appointment(ctx, a.TenantID, apptID)
	if err != nil {
		return Appointment{}, ErrInternal
	}
	if !ok || appt.TenantID != a.TenantID {
		return Appointment{}, s.guard.NotFound(ctx, a.TenantID, a, obj)
	}
	obj.ClientRef = appt.ClientRef
	if err := s.guard.Check(ctx, a.TenantID, a, authz.ActionWrite, obj, phiguard.P1, guard.CheckOptions{Hidden: true}); err != nil {
		return Appointment{}, err
	}
	if a.UserID != appt.ClinicianID {
		_ = s.record(ctx, a.TenantID, a.UserID, authz.AuditDeny, "", guard.OutcomeDenied)
		return Appointment{}, ErrForbidden
	}
	if !appt.Synthetic {
		return Appointment{}, ErrInvalid
	}
	return appt, nil
}

// Open opens the video visit for apptID. Only the appointment's clinician may
// open it, only when the clinic has video visits on, only for a booked or
// confirmed appointment, and only inside its opening window. It creates the
// room, stores the visit as scheduled with one link for each side, valid
// until the appointment ends, and returns both links' secrets.
func (s *Service) Open(ctx context.Context, a authz.Actor, apptID string) (Opened, error) {
	if !ids.IsUUID(apptID) || !ids.IsUUID(a.TenantID) {
		return Opened{}, ErrInvalid
	}
	appt, err := s.staff(ctx, a, apptID)
	if err != nil {
		return Opened{}, err
	}
	on, err := s.settings.Bool(ctx, a.TenantID, telehealth.KeyEnabled)
	if err != nil {
		return Opened{}, ErrInternal
	}
	if !on {
		return Opened{}, ErrForbidden
	}
	if !appt.Bookable {
		return Opened{}, ErrInvalid
	}
	early, err := telehealth.OpenEarly(ctx, s.settings, a.TenantID)
	if err != nil {
		return Opened{}, ErrInternal
	}
	now := s.now()
	if !telehealth.CanOpen(appt.Start, appt.End, now, early) {
		return Opened{}, ErrNotOpenYet
	}
	if _, live, err := s.store.LiveVisit(ctx, a.TenantID, apptID); err != nil {
		return Opened{}, ErrInternal
	} else if live {
		return Opened{}, ErrConflict
	}

	visitID, err := ids.NewUUID()
	if err != nil {
		return Opened{}, ErrInternal
	}
	room, err := s.provider.CreateRoom(ctx, a.TenantID, visitID)
	if err != nil {
		return Opened{}, ErrInternal
	}
	v := telehealth.Visit{
		ID: visitID, TenantID: a.TenantID, AppointmentID: apptID, ClinicianID: appt.ClinicianID,
		Provider: s.provider.Name(), ProviderRoom: room, Status: telehealth.Scheduled,
		Synthetic: true, CreatedAt: now, UpdatedAt: now,
	}
	out := Opened{Visit: v}
	var tokens []telehealth.JoinToken
	for _, role := range []telehealth.Role{telehealth.ClinicianRole, telehealth.ClientRole} {
		secret, hash, err := telehealth.NewToken()
		if err != nil {
			_ = s.provider.CloseRoom(ctx, a.TenantID, room)
			return Opened{}, ErrInternal
		}
		id, err := ids.NewUUID()
		if err != nil {
			_ = s.provider.CloseRoom(ctx, a.TenantID, room)
			return Opened{}, ErrInternal
		}
		tokens = append(tokens, telehealth.JoinToken{
			ID: id, TenantID: a.TenantID, VisitID: visitID, Role: role, Hash: hash,
			ExpiresAt: appt.End.UTC(), Synthetic: true,
		})
		if role == telehealth.ClinicianRole {
			out.ClinicianSecret = secret
		} else {
			out.ClientSecret = secret
		}
	}
	if err := s.store.CreateVisit(ctx, v, tokens); err != nil {
		_ = s.provider.CloseRoom(ctx, a.TenantID, room)
		if errors.Is(err, ErrLiveVisitExists) {
			return Opened{}, ErrConflict
		}
		return Opened{}, ErrInternal
	}
	if err := s.record(ctx, a.TenantID, a.UserID, telehealth.EventVisitOpened, visitID, guard.OutcomeAllowed); err != nil {
		return Opened{}, ErrInternal
	}
	return out, nil
}

// refusedHash is compared against when no token matches, so an unknown link
// costs the same work as a known one.
var refusedHash = telehealth.HashToken("visitsvc-no-such-link-visitsvc-no-such-lin")

// Join admits one side of a visit by its link. The link is single-use: it is
// marked used here, and a second use is refused. When the client joins a
// scheduled visit it goes to waiting if the clinic has the waiting room on,
// or straight to in progress if not. Every failure returns ErrLinkRefused.
func (s *Service) Join(ctx context.Context, tenantID, secret string) (Joined, error) {
	now := s.now()
	if !ids.IsUUID(tenantID) {
		subtle.ConstantTimeCompare(refusedHash[:], refusedHash[:])
		return Joined{}, ErrLinkRefused
	}
	hash := telehealth.HashToken(secret)
	t, ok, err := s.store.TokenByHash(ctx, tenantID, hash)
	if err != nil {
		return Joined{}, ErrInternal
	}
	if !ok {
		subtle.ConstantTimeCompare(hash[:], refusedHash[:])
		_ = s.record(ctx, tenantID, "", telehealth.EventVisitJoinRefused, "", guard.OutcomeDenied)
		return Joined{}, ErrLinkRefused
	}
	if telehealth.CheckToken(t, secret, now) != nil {
		_ = s.record(ctx, tenantID, "", telehealth.EventVisitJoinRefused, t.VisitID, guard.OutcomeDenied)
		return Joined{}, ErrLinkRefused
	}
	v, ok, err := s.store.GetVisit(ctx, tenantID, t.VisitID)
	if err != nil {
		return Joined{}, ErrInternal
	}
	if !ok || v.Status.Final() {
		_ = s.record(ctx, tenantID, "", telehealth.EventVisitJoinRefused, t.VisitID, guard.OutcomeDenied)
		return Joined{}, ErrLinkRefused
	}
	used, err := s.store.UseToken(ctx, tenantID, t.ID, now)
	if err != nil {
		return Joined{}, ErrInternal
	}
	if !used {
		_ = s.record(ctx, tenantID, "", telehealth.EventVisitJoinRefused, t.VisitID, guard.OutcomeDenied)
		return Joined{}, ErrLinkRefused
	}

	actor := ""
	event := telehealth.EventVisitJoined
	if t.Role == telehealth.ClinicianRole {
		actor = v.ClinicianID
	} else if v.Status == telehealth.Scheduled {
		wait, err := s.settings.Bool(ctx, tenantID, telehealth.KeyWaitingRoom)
		if err != nil {
			return Joined{}, ErrInternal
		}
		if wait {
			v.Status, event = telehealth.Waiting, telehealth.EventVisitClientWaiting
		} else {
			v.Status, event = telehealth.InProgress, telehealth.EventVisitStarted
			v.OpenedAt = &now
		}
		v.UpdatedAt = now
		if err := s.store.UpdateVisit(ctx, v); err != nil {
			return Joined{}, ErrInternal
		}
	}
	if err := s.record(ctx, tenantID, actor, event, v.ID, guard.OutcomeAllowed); err != nil {
		return Joined{}, ErrInternal
	}
	return Joined{Visit: v, Role: t.Role}, nil
}

// visit loads a visit and runs the staff checks on its appointment.
func (s *Service) visit(ctx context.Context, a authz.Actor, visitID string) (telehealth.Visit, error) {
	if !ids.IsUUID(visitID) || !ids.IsUUID(a.TenantID) {
		return telehealth.Visit{}, ErrInvalid
	}
	v, ok, err := s.store.GetVisit(ctx, a.TenantID, visitID)
	if err != nil {
		return telehealth.Visit{}, ErrInternal
	}
	if !ok {
		return telehealth.Visit{}, s.guard.NotFound(ctx, a.TenantID, a, authz.Object{TenantID: a.TenantID, Type: ObjectType, ID: visitID})
	}
	if _, err := s.staff(ctx, a, v.AppointmentID); err != nil {
		return telehealth.Visit{}, err
	}
	return v, nil
}

// Admit lets a waiting client in: the visit goes from waiting to in progress.
func (s *Service) Admit(ctx context.Context, a authz.Actor, visitID string) (telehealth.Visit, error) {
	v, err := s.visit(ctx, a, visitID)
	if err != nil {
		return telehealth.Visit{}, err
	}
	if v.Status != telehealth.Waiting {
		return telehealth.Visit{}, ErrInvalid
	}
	now := s.now()
	v.Status, v.OpenedAt, v.UpdatedAt = telehealth.InProgress, &now, now
	if err := s.store.UpdateVisit(ctx, v); err != nil {
		return telehealth.Visit{}, ErrInternal
	}
	if err := s.record(ctx, a.TenantID, a.UserID, telehealth.EventVisitStarted, v.ID, guard.OutcomeAllowed); err != nil {
		return telehealth.Visit{}, ErrInternal
	}
	return v, nil
}

// End closes the visit and its room. A visit in progress ends; one that
// never started (scheduled or waiting) is cancelled. A visit already over is
// refused with ErrInvalid.
func (s *Service) End(ctx context.Context, a authz.Actor, visitID string) (telehealth.Visit, error) {
	v, err := s.visit(ctx, a, visitID)
	if err != nil {
		return telehealth.Visit{}, err
	}
	to, event := telehealth.Cancelled, telehealth.EventVisitCancelled
	if v.Status == telehealth.InProgress {
		to, event = telehealth.Ended, telehealth.EventVisitEnded
	}
	if telehealth.Transition(v.Status, to) != nil {
		return telehealth.Visit{}, ErrInvalid
	}
	now := s.now()
	v.Status, v.UpdatedAt = to, now
	if to == telehealth.Ended {
		v.EndedAt = &now
	}
	if err := s.store.UpdateVisit(ctx, v); err != nil {
		return telehealth.Visit{}, ErrInternal
	}
	if err := s.provider.CloseRoom(ctx, a.TenantID, v.ProviderRoom); err != nil && !errors.Is(err, telehealth.ErrRoomNotFound) {
		return telehealth.Visit{}, ErrInternal
	}
	if err := s.record(ctx, a.TenantID, a.UserID, event, v.ID, guard.OutcomeAllowed); err != nil {
		return telehealth.Visit{}, ErrInternal
	}
	return v, nil
}

// Visit returns a visit to its own clinician, through the same checks as
// Admit and End, and changes nothing.
func (s *Service) Visit(ctx context.Context, a authz.Actor, visitID string) (telehealth.Visit, error) {
	return s.visit(ctx, a, visitID)
}

// LiveVisitFor returns the appointment's open visit (scheduled, waiting or
// in progress), so its clinician can find it again, for example after the
// app restarts. Only the appointment's own clinician gets it; anyone else,
// and an appointment with no open visit, reads as not found. The client's
// link is never returned again.
func (s *Service) LiveVisitFor(ctx context.Context, a authz.Actor, apptID string) (telehealth.Visit, error) {
	if !ids.IsUUID(apptID) || !ids.IsUUID(a.TenantID) {
		return telehealth.Visit{}, ErrInvalid
	}
	if _, err := s.staff(ctx, a, apptID); err != nil {
		if err == ErrForbidden {
			return telehealth.Visit{}, ErrNotFound
		}
		return telehealth.Visit{}, err
	}
	v, live, err := s.store.LiveVisit(ctx, a.TenantID, apptID)
	if err != nil {
		return telehealth.Visit{}, ErrInternal
	}
	if !live {
		return telehealth.Visit{}, s.guard.NotFound(ctx, a.TenantID, a, authz.Object{TenantID: a.TenantID, Type: ObjectType, ID: apptID})
	}
	return v, nil
}
