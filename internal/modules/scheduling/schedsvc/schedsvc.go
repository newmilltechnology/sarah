// Package schedsvc is the scheduling service for clinic appointments.
//
// It reads and writes appointments through a Store, checks every action against
// the core's authorization layer (internal/authz) and the scheduling rules
// (internal/modules/scheduling/access), checks the client through the Client
// Record module's published boundary (internal/modules/customers/custapi),
// checks time conflicts with internal/modules/scheduling/availability, and
// writes exactly one audit event per call to the core's chain
// (internal/audit). Access is denied by default: an action is allowed only when
// the core decision allows it, the scheduling rules allow it, and the client
// checks pass.
//
// There is no database and no network here. A Store abstracts storage, a
// Policies source supplies each tenant's switches and care-team source, a
// custapi.Reader supplies client summaries, and a clock supplies the current
// time for cancellation and update stamps. Synthetic data only: the test
// MemoryStore refuses any appointment that does not carry Synthetic true.
//
// A missing appointment and a refusal by the core decision, the scheduling
// rules or the client reader all return the same ErrNotFound, so the service is
// not an existence oracle. A validation failure returns ErrInvalid; a
// double-booking returns ErrConflict. ErrConflict and ErrInvalid are distinct
// error values even though phiguard has only one invalid code, because a caller
// must be able to tell a conflict from malformed input. No error carries a
// value; each is a phiguard.ClientError holding a code only.
//
// Audit fields hold ids and coarse labels only: the appointment id, the actor's
// user id, the tenant id, an action name, an outcome and a source. They never
// hold a client id, a client name, an appointment time or a status.
package schedsvc

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/access"
	"newmill-platform/internal/modules/scheduling/availability"
	"newmill-platform/internal/modules/scheduling/schedapi"
	"newmill-platform/internal/phiguard"
)

// CancelWindow is the only place the default cancellation window is set.
const CancelWindow = 24 * time.Hour

// Fixed audit fields every event this package writes carries.
const (
	auditActionBook       = "scheduling.appointment.book"
	auditActionMove       = "scheduling.appointment.move"
	auditActionCancel     = "scheduling.appointment.cancel"
	auditActionAttendance = "scheduling.appointment.attendance"

	auditObjectType = "appointment"
	auditSource     = "schedsvc"
)

// outcome is the audit outcome of one call. It is chosen by the mechanism that
// ended the call, not by the error returned, so a refusal and a missing record
// that both return ErrNotFound still differ in the audit log.
type outcome string

const (
	outcomeAllowed  outcome = "allowed"
	outcomeDenied   outcome = "denied"
	outcomeNotFound outcome = "not_found"
	outcomeError    outcome = "error"
)

var (
	// ErrMissingDependency means New was given a nil Store, Policies, Writer,
	// custapi.Reader or clock.
	ErrMissingDependency = errors.New("schedsvc: missing dependency")

	// ErrNotSynthetic means an appointment without Synthetic true was offered
	// to a MemoryStore, which the Synthetic-Data Rule v1 forbids.
	ErrNotSynthetic = errors.New("schedsvc: appointment must carry Synthetic true")

	// ErrNotFound is used for a missing appointment and for every refusal by
	// the core decision, the scheduling rules or the client reader. It is the
	// custapi package's own not-found value, so both cases share one value.
	ErrNotFound = custapi.ErrNotFound

	// ErrConflict is a double-booking. It is a distinct value from ErrInvalid
	// even though both carry phiguard's invalid code.
	ErrConflict = &phiguard.ClientError{Code: phiguard.ErrInvalid}

	// ErrInvalid is malformed appointment input, an invalid status transition,
	// or a non-synthetic appointment. It is a distinct value from ErrConflict.
	ErrInvalid = &phiguard.ClientError{Code: phiguard.ErrInvalid}
)

// Store stores appointments. Implementations must be safe for concurrent use.
// Get reports whether the appointment was found. ListForStaff returns every
// appointment in the tenant that overlaps [from, to) and belongs to staffID;
// an empty staffID lists every appointment in the tenant. Create and Update
// store an appointment and must refuse one without Synthetic true.
type Store interface {
	Get(ctx context.Context, tenantID, apptID string) (scheduling.Appointment, bool, error)
	ListForStaff(ctx context.Context, tenantID, staffID string, from, to time.Time) ([]scheduling.Appointment, error)
	Create(ctx context.Context, appt scheduling.Appointment) error
	Update(ctx context.Context, appt scheduling.Appointment) error
}

// Policies is where the service gets a tenant's switches and care-team source,
// as an authz.Policy for the core decision to apply.
type Policies interface {
	Policy(ctx context.Context, tenantID string) (authz.Policy, error)
}

// storeKey indexes a MemoryStore by tenant and appointment.
type storeKey struct {
	tenantID string
	apptID   string
}

// MemoryStore is an in-memory Store for tests. It is safe for concurrent use
// and stores a private copy of every appointment, so callers cannot reach its
// records through the values they pass in or get back.
type MemoryStore struct {
	mu    sync.RWMutex
	items map[storeKey]scheduling.Appointment
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{items: make(map[storeKey]scheduling.Appointment)}
}

// Put stores a, replacing any appointment already stored under the same tenant
// and id. Per the Synthetic-Data Rule v1 it refuses an appointment that does not
// carry Synthetic true, returning ErrNotSynthetic and storing nothing.
func (m *MemoryStore) Put(a scheduling.Appointment) error {
	if !a.Synthetic {
		return ErrNotSynthetic
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items == nil {
		m.items = make(map[storeKey]scheduling.Appointment)
	}
	m.items[storeKey{tenantID: a.TenantID, apptID: a.ID}] = cloneAppointment(a)
	return nil
}

// Get implements Store. It returns a private copy so the caller cannot mutate
// what the store holds.
func (m *MemoryStore) Get(ctx context.Context, tenantID, apptID string) (scheduling.Appointment, bool, error) {
	_ = ctx
	m.mu.RLock()
	defer m.mu.RUnlock()
	a, ok := m.items[storeKey{tenantID: tenantID, apptID: apptID}]
	if !ok {
		return scheduling.Appointment{}, false, nil
	}
	return cloneAppointment(a), true, nil
}

// ListForStaff implements Store. An empty staffID lists every
// appointment in the tenant, which the service uses for room conflicts. Only
// appointments overlapping [from, to) are returned.
func (m *MemoryStore) ListForStaff(ctx context.Context, tenantID, staffID string, from, to time.Time) ([]scheduling.Appointment, error) {
	_ = ctx
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []scheduling.Appointment
	for _, a := range m.items {
		if a.TenantID != tenantID {
			continue
		}
		if staffID != "" && a.StaffID != staffID {
			continue
		}
		if !a.End.After(from) || !a.Start.Before(to) {
			continue
		}
		out = append(out, cloneAppointment(a))
	}
	slices.SortFunc(out, func(a, b scheduling.Appointment) int {
		if c := a.Start.Compare(b.Start); c != 0 {
			return c
		}
		return compareStrings(a.ID, b.ID)
	})
	return out, nil
}

// Create implements Store. It refuses non-synthetic appointments.
func (m *MemoryStore) Create(ctx context.Context, appt scheduling.Appointment) error {
	_ = ctx
	return m.Put(appt)
}

// Update implements Store. It refuses non-synthetic appointments and an
// appointment the store does not hold.
func (m *MemoryStore) Update(ctx context.Context, appt scheduling.Appointment) error {
	_ = ctx
	if !appt.Synthetic {
		return ErrNotSynthetic
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	key := storeKey{tenantID: appt.TenantID, apptID: appt.ID}
	if _, ok := m.items[key]; !ok {
		return errors.New("schedsvc: appointment not in store")
	}
	m.items[key] = cloneAppointment(appt)
	return nil
}

// cloneAppointment returns a copy of a. Appointment holds no slices or
// pointers, so the copy shares no mutable state with the original.
func cloneAppointment(a scheduling.Appointment) scheduling.Appointment {
	return a
}

func compareStrings(a, b string) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// Service applies the core authorization, the scheduling rules, the client
// reader, validation, conflict checks and the audit chain to appointments. It
// is safe for concurrent use once built: it holds no mutable state of its own,
// and its Store, Policies, Writer, Reader and clock are each responsible for
// their own concurrency.
type Service struct {
	store    Store
	policies Policies
	writer   *audit.Writer
	reader   custapi.Reader
	clock    func() time.Time
	layer    *schedapi.Layer
}

// UseLayer adds l's access rules to what List shows in full. Call it once,
// while wiring, before the service is used.
func (s *Service) UseLayer(l *schedapi.Layer) { s.layer = l }

var _ schedapi.Appointments = (*Service)(nil)

// New returns a Service over store, policies, writer, reader and clock. Every
// one must be set; New returns ErrMissingDependency wrapped with the name of
// the missing field when one is nil.
func New(store Store, policies Policies, writer *audit.Writer, reader custapi.Reader, clock func() time.Time) (*Service, error) {
	if store == nil {
		return nil, fmt.Errorf("schedsvc: New: %w: store", ErrMissingDependency)
	}
	if policies == nil {
		return nil, fmt.Errorf("schedsvc: New: %w: policies", ErrMissingDependency)
	}
	if writer == nil {
		return nil, fmt.Errorf("schedsvc: New: %w: writer", ErrMissingDependency)
	}
	if reader == nil {
		return nil, fmt.Errorf("schedsvc: New: %w: reader", ErrMissingDependency)
	}
	if clock == nil {
		return nil, fmt.Errorf("schedsvc: New: %w: clock", ErrMissingDependency)
	}
	return &Service{store: store, policies: policies, writer: writer, reader: reader, clock: clock}, nil
}

// auditOne writes the one audit event this call owes into the actor's chain and
// returns a fail-closed internal-code error when the write fails. A call with an
// empty actor tenant has no chain to write into.
func (s *Service) auditOne(ctx context.Context, actor authz.Actor, apptID, action string, oc outcome) error {
	if actor.TenantID == "" {
		return &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	e := audit.Event{
		TenantID:    actor.TenantID,
		ActorUserID: actor.UserID,
		Action:      action,
		ObjectType:  auditObjectType,
		ObjectID:    apptID,
		Outcome:     string(oc),
		Source:      auditSource,
	}
	if err := s.writer.Record(ctx, e); err != nil {
		return &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	return nil
}

// refused audits a refusal and returns target. If the audit write fails, the
// audit error is returned instead, so the call fails and no store change is
// made.
func (s *Service) refused(ctx context.Context, actor authz.Actor, apptID, action string, oc outcome, target error) error {
	if err := s.auditOne(ctx, actor, apptID, action, oc); err != nil {
		return err
	}
	return target
}

// internalFailure audits a dependency failure with outcome "error" and returns
// the internal code. If that audit write also fails, the caller still sees only
// the internal code.
func (s *Service) internalFailure(ctx context.Context, actor authz.Actor, apptID, action string) error {
	_ = s.auditOne(ctx, actor, apptID, action, outcomeError)
	return &phiguard.ClientError{Code: phiguard.ErrInternal}
}

// decideAndAccess runs the core decision and the scheduling rule for one
// appointment and client reference. It returns false when either refuses.
func (s *Service) decideAndAccess(ctx context.Context, actor authz.Actor, action access.Action, appt scheduling.Appointment, customerRef string, policy authz.Policy) bool {
	obj := authz.Object{
		TenantID:  appt.TenantID,
		Type:      auditObjectType,
		ID:        appt.ID,
		ClientRef: customerRef,
	}
	d := decide(policy, actor, authz.ActionWrite, obj, phiguard.P1)
	return d.Allowed && access.Can(actor, action, appt)
}

// loadAuthorized loads an appointment for Move, Cancel or MarkAttendance. Before
// loading, it runs the core decision and scheduling rule on a shell carrying
// only the id and tenant. That shell cannot carry the appointment's client
// reference or clinician id, so a clinician's P1 write decision is refused even
// for the clinician's own appointment. Only that missing-reference refusal is
// deferred to the loaded appointment; every other refusal stops before the
// store is read. After loading, the same two checks run on the loaded
// appointment. A refused appointment is never returned.
func (s *Service) loadAuthorized(ctx context.Context, actor authz.Actor, action access.Action, auditAction, apptID string) (scheduling.Appointment, authz.Policy, error) {
	if actor.TenantID == "" {
		return scheduling.Appointment{}, authz.Policy{}, ErrNotFound
	}
	policy, err := s.policies.Policy(ctx, actor.TenantID)
	if err != nil {
		return scheduling.Appointment{}, authz.Policy{}, s.internalFailure(ctx, actor, apptID, auditAction)
	}

	shell := scheduling.Appointment{
		ID:        apptID,
		TenantID:  actor.TenantID,
		Synthetic: true,
	}
	shellObj := authz.Object{TenantID: actor.TenantID, Type: auditObjectType, ID: apptID}
	shellDecision := decide(policy, actor, authz.ActionWrite, shellObj, phiguard.P1)
	shellAccess := access.Can(actor, action, shell)

	if !shellDecision.Allowed || !shellAccess {
		// A suite role passes the core as front desk (decide) but, like a
		// clinician, needs the loaded appointment's StaffID for access.Can.
		deferredClinician := !actor.Disabled && actor.UserID != "" &&
			((actor.Role == authz.RoleClinician && shellDecision.Reason == authz.ReasonDenied) ||
				(access.SuiteRole(actor.Role) && shellDecision.Allowed))
		if !deferredClinician {
			return scheduling.Appointment{}, policy, s.refused(ctx, actor, apptID, auditAction, outcomeDenied, ErrNotFound)
		}
	}

	appt, found, err := s.store.Get(ctx, actor.TenantID, apptID)
	if err != nil {
		return scheduling.Appointment{}, policy, s.internalFailure(ctx, actor, apptID, auditAction)
	}
	if !found {
		return scheduling.Appointment{}, policy, s.refused(ctx, actor, apptID, auditAction, outcomeNotFound, ErrNotFound)
	}

	if !s.decideAndAccess(ctx, actor, action, appt, appt.CustomerRef, policy) {
		return scheduling.Appointment{}, policy, s.refused(ctx, actor, appt.ID, auditAction, outcomeDenied, ErrNotFound)
	}
	return appt, policy, nil
}

// conflict reports whether candidate overlaps another appointment of the same
// clinician, or another appointment in the same room when RoomID is set.
// Cancelled and LateCancelled appointments are ignored, as is candidate itself.
func (s *Service) conflict(ctx context.Context, candidate scheduling.Appointment) (bool, error) {
	from := candidate.Start.Add(-scheduling.MaxLength)
	to := candidate.End.Add(scheduling.MaxLength)
	cand := availability.Interval{Start: candidate.Start, End: candidate.End}

	staffAppts, err := s.store.ListForStaff(ctx, candidate.TenantID, candidate.StaffID, from, to)
	if err != nil {
		return false, err
	}
	staffSpans := make([]availability.Interval, 0, len(staffAppts))
	for _, a := range staffAppts {
		if a.ID == candidate.ID {
			continue
		}
		if a.Status == scheduling.Cancelled || a.Status == scheduling.LateCancelled {
			continue
		}
		staffSpans = append(staffSpans, availability.Interval{Start: a.Start, End: a.End})
	}
	if len(availability.Conflicts(staffSpans, cand)) > 0 {
		return true, nil
	}

	if candidate.RoomID == "" {
		return false, nil
	}
	roomAppts, err := s.store.ListForStaff(ctx, candidate.TenantID, "", from, to)
	if err != nil {
		return false, err
	}
	roomSpans := make([]availability.Interval, 0, len(roomAppts))
	for _, a := range roomAppts {
		if a.ID == candidate.ID {
			continue
		}
		if a.RoomID != candidate.RoomID {
			continue
		}
		if a.Status == scheduling.Cancelled || a.Status == scheduling.LateCancelled {
			continue
		}
		roomSpans = append(roomSpans, availability.Interval{Start: a.Start, End: a.End})
	}
	return len(availability.Conflicts(roomSpans, cand)) > 0, nil
}

// Book creates an appointment. In order it runs the core decision, the
// scheduling rule, the client reader and active-status check, validation, and
// the conflict checks. It audits the allowed call before storing it, so a
// failed audit leaves the store unchanged.
func (s *Service) Book(ctx context.Context, actor authz.Actor, appt scheduling.Appointment) (scheduling.Appointment, error) {
	if actor.TenantID == "" {
		return scheduling.Appointment{}, ErrNotFound
	}
	policy, err := s.policies.Policy(ctx, actor.TenantID)
	if err != nil {
		return scheduling.Appointment{}, s.internalFailure(ctx, actor, appt.ID, auditActionBook)
	}

	obj := authz.Object{TenantID: actor.TenantID, Type: auditObjectType, ID: appt.ID, ClientRef: appt.CustomerRef}
	d := decide(policy, actor, authz.ActionWrite, obj, phiguard.P1)
	if !d.Allowed {
		return scheduling.Appointment{}, s.refused(ctx, actor, appt.ID, auditActionBook, outcomeDenied, ErrNotFound)
	}
	if !access.Can(actor, access.Book, appt) {
		return scheduling.Appointment{}, s.refused(ctx, actor, appt.ID, auditActionBook, outcomeDenied, ErrNotFound)
	}

	summary, err := s.reader.GetSummary(ctx, actor.TenantID, actor, appt.CustomerRef)
	if err != nil {
		if errors.Is(err, custapi.ErrNotFound) {
			return scheduling.Appointment{}, s.refused(ctx, actor, appt.ID, auditActionBook, outcomeNotFound, ErrNotFound)
		}
		return scheduling.Appointment{}, s.internalFailure(ctx, actor, appt.ID, auditActionBook)
	}
	if summary.Status != custapi.StatusActive {
		return scheduling.Appointment{}, s.refused(ctx, actor, appt.ID, auditActionBook, outcomeDenied, ErrNotFound)
	}

	if err := appt.Validate(); err != nil {
		return scheduling.Appointment{}, s.refused(ctx, actor, appt.ID, auditActionBook, outcomeDenied, ErrInvalid)
	}
	if !appt.Synthetic {
		return scheduling.Appointment{}, s.refused(ctx, actor, appt.ID, auditActionBook, outcomeDenied, ErrInvalid)
	}

	conflict, err := s.conflict(ctx, appt)
	if err != nil {
		return scheduling.Appointment{}, s.internalFailure(ctx, actor, appt.ID, auditActionBook)
	}
	if conflict {
		return scheduling.Appointment{}, s.refused(ctx, actor, appt.ID, auditActionBook, outcomeDenied, ErrConflict)
	}

	if err := s.auditOne(ctx, actor, appt.ID, auditActionBook, outcomeAllowed); err != nil {
		return scheduling.Appointment{}, err
	}
	if err := s.store.Create(ctx, appt); err != nil {
		return scheduling.Appointment{}, &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	return appt, nil
}

// Move changes an appointment's start and end. It loads the appointment behind
// the two checks and refuses a final appointment (Cancelled, LateCancelled,
// NoShow or Attended) with ErrInvalid before changing its times. Booked and
// Confirmed appointments are validated, checked for a conflict, audited as
// allowed, and only then updated in the store.
func (s *Service) Move(ctx context.Context, actor authz.Actor, apptID string, newStart, newEnd time.Time) (scheduling.Appointment, error) {
	appt, _, err := s.loadAuthorized(ctx, actor, access.Move, auditActionMove, apptID)
	if err != nil {
		return scheduling.Appointment{}, err
	}

	if appt.Status == scheduling.Cancelled || appt.Status == scheduling.LateCancelled ||
		appt.Status == scheduling.NoShow || appt.Status == scheduling.Attended {
		return scheduling.Appointment{}, s.refused(ctx, actor, appt.ID, auditActionMove, outcomeDenied, ErrInvalid)
	}

	appt.Start = newStart
	appt.End = newEnd
	if err := appt.Validate(); err != nil {
		return scheduling.Appointment{}, s.refused(ctx, actor, appt.ID, auditActionMove, outcomeDenied, ErrInvalid)
	}

	conflict, err := s.conflict(ctx, appt)
	if err != nil {
		return scheduling.Appointment{}, s.internalFailure(ctx, actor, appt.ID, auditActionMove)
	}
	if conflict {
		return scheduling.Appointment{}, s.refused(ctx, actor, appt.ID, auditActionMove, outcomeDenied, ErrConflict)
	}

	appt.UpdatedAt = s.clock()
	if err := s.auditOne(ctx, actor, appt.ID, auditActionMove, outcomeAllowed); err != nil {
		return scheduling.Appointment{}, err
	}
	if err := s.store.Update(ctx, appt); err != nil {
		return scheduling.Appointment{}, &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	return appt, nil
}

// Cancel cancels an appointment. It loads the appointment behind the two checks,
// validates it, computes the cancellation status with the fixed CancelWindow and
// the clock, checks the transition, audits the allowed call, and then updates.
func (s *Service) Cancel(ctx context.Context, actor authz.Actor, apptID string) (scheduling.Appointment, error) {
	appt, _, err := s.loadAuthorized(ctx, actor, access.Cancel, auditActionCancel, apptID)
	if err != nil {
		return scheduling.Appointment{}, err
	}
	if err := appt.Validate(); err != nil {
		return scheduling.Appointment{}, s.refused(ctx, actor, appt.ID, auditActionCancel, outcomeDenied, ErrInvalid)
	}

	status := scheduling.CancelStatus(appt.Start, s.clock(), CancelWindow)
	if err := scheduling.Transition(appt.Status, status); err != nil {
		return scheduling.Appointment{}, s.refused(ctx, actor, appt.ID, auditActionCancel, outcomeDenied, ErrInvalid)
	}
	appt.Status = status
	appt.UpdatedAt = s.clock()

	if err := s.auditOne(ctx, actor, appt.ID, auditActionCancel, outcomeAllowed); err != nil {
		return scheduling.Appointment{}, err
	}
	if err := s.store.Update(ctx, appt); err != nil {
		return scheduling.Appointment{}, &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	return appt, nil
}

// MarkAttendance records whether the client attended. It loads the appointment
// behind the two checks, validates it, checks the transition to Attended or
// NoShow, audits the allowed call, and then updates.
func (s *Service) MarkAttendance(ctx context.Context, actor authz.Actor, apptID string, attended bool) (scheduling.Appointment, error) {
	appt, _, err := s.loadAuthorized(ctx, actor, access.MarkAttendance, auditActionAttendance, apptID)
	if err != nil {
		return scheduling.Appointment{}, err
	}
	if err := appt.Validate(); err != nil {
		return scheduling.Appointment{}, s.refused(ctx, actor, appt.ID, auditActionAttendance, outcomeDenied, ErrInvalid)
	}

	status := scheduling.NoShow
	if attended {
		status = scheduling.Attended
	}
	if err := scheduling.Transition(appt.Status, status); err != nil {
		return scheduling.Appointment{}, s.refused(ctx, actor, appt.ID, auditActionAttendance, outcomeDenied, ErrInvalid)
	}
	appt.Status = status
	appt.UpdatedAt = s.clock()

	if err := s.auditOne(ctx, actor, appt.ID, auditActionAttendance, outcomeAllowed); err != nil {
		return scheduling.Appointment{}, err
	}
	if err := s.store.Update(ctx, appt); err != nil {
		return scheduling.Appointment{}, &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	return appt, nil
}

// decide is the core decision for scheduling. A suite role (an instructor,
// technician, attendant or trainer: a module role that is not a property
// role) is refused every core object by Decide, yet it works its own
// appointments, so it is decided as front desk at P1 only, the way
// DecideCustomer does; access.Can then limits it to the appointments whose
// StaffID is its own, and it gets no busy blocks. Every other role gets
// Decide unchanged.
func decide(policy authz.Policy, actor authz.Actor, act authz.Action, obj authz.Object, c phiguard.Class) authz.Decision {
	if !access.SuiteRole(actor.Role) || c != phiguard.P1 {
		return policy.Decide(actor, act, obj, c)
	}
	asDesk := actor
	asDesk.Role = authz.RoleFrontDesk
	return policy.Decide(asDesk, act, obj, c)
}
