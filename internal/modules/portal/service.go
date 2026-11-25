package portal

import (
	"context"
	"errors"
	"strings"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/settings"
)

// Audit labels. Ids and coarse outcomes only: no token, hash, answer, name,
// contact or date ever enters the chain.
const (
	AuditLinkMade         = "portal_link.made"
	AuditLinkCheck        = "portal_link.check"
	AuditLinkLocked       = "portal_link.locked"
	AuditLinkUsed         = "portal_link.used"
	AuditLinkRevoked      = "portal_link.revoked"
	AuditLinkList         = "portal_link.list"
	AuditSubmissionStored = "portal_submission.stored"
	AuditSubmissionRead   = "portal_submission.read"
	AuditBookingRequested = "portal_booking_request.made"
	AuditBookingDecided   = "portal_booking_request.decided"
	AuditSubmissionList   = "portal_submission.list"
	AuditBookingList      = "portal_booking_request.list"
	AuditFormAdded        = "portal_form.added"
	ObjectForm            = "portal_form"

	ObjectLink       = "portal_link"
	ObjectSubmission = "portal_submission"
	ObjectBooking    = "portal_booking_request"

	OutcomeAllowed  = "allowed"
	OutcomeDenied   = "denied"
	OutcomeError    = "error"
	OutcomeNotFound = "not_found"

	auditSource = "portal"
)

// BirthDates checks a date of birth against the one on file for a client,
// by year, month and day, so this package never reaches into the customers
// module and never sees the date on file. A client with no date on file (or
// none at all) is ErrNoBirthDate.
// Clinical layer (plan v2): intake, moves there; wording left as is.
type BirthDates interface {
	VerifyBirthDate(ctx context.Context, tenantID, clientID string, birthDate time.Time) (bool, error)
}

// ErrNoBirthDate is what BirthDates returns when there is no date of birth
// on file to check against.
var ErrNoBirthDate = errors.New("portal: no date of birth on file")

// StaffOp is something staff do in the portal.
type StaffOp string

// The staff operations the gate is asked about.
const (
	OpMakeLink       StaffOp = "portal.make_link"
	OpRevokeLink     StaffOp = "portal.revoke_link"
	OpReadSubmission StaffOp = "portal.read_submission"
	OpDecideBooking  StaffOp = "portal.decide_booking"
	// OpListSubmissions lists a client's submissions by status only: ids
	// and times, never answers.
	OpListSubmissions StaffOp = "portal.list_submissions"
	// OpListBookings lists the business's booking requests, requester
	// included.
	OpListBookings StaffOp = "portal.list_bookings"
	// OpListForms lists the clinic's forms, to pick one for a link.
	OpListForms StaffOp = "portal.list_forms"
	// OpAddForm adds a form version to the clinic.
	OpAddForm StaffOp = "portal.add_form"
)

// StaffGate decides whether a staff actor may do op for a client (empty for
// an operation not about one client). It is supplied by the wiring step; a
// Service without one refuses every staff operation.
type StaffGate interface {
	Allow(ctx context.Context, a authz.Actor, op StaffOp, clientID string) (bool, error)
}

// Config is what a Service needs.
type Config struct {
	Store      Store
	BirthDates BirthDates
	// Gate decides staff operations; nil refuses them all.
	Gate   StaffGate
	Writer *audit.Writer
	// Clock defaults to time.Now.
	Clock func() time.Time
	// Settings supplies each clinic's portal settings (see Settings()); its
	// Registry must hold the portal's declarations.
	Settings *settings.Settings
	// Booker books a confirmed request in Scheduling; nil refuses every
	// confirmation.
	Booker Booker
	// Purposes is the build's link purposes, for revoking a link by its
	// purpose; nil knows intake only.
	Purposes *Purposes
}

// Service is the portal behind the audit chain and the staff gate.
type Service struct {
	store    Store
	births   BirthDates
	gate     StaffGate
	writer   *audit.Writer
	clock    func() time.Time
	settings *settings.Settings
	booker   Booker
	purposes *Purposes
}

// NewService returns a Service. Store, BirthDates, Writer and Settings (with
// a Registry holding the portal's declarations, and a Store) are required.
func NewService(c Config) (*Service, error) {
	if c.Store == nil || c.BirthDates == nil || c.Writer == nil {
		return nil, errors.New("portal: store, birth dates and audit writer are required")
	}
	if c.Settings == nil || c.Settings.Registry == nil || c.Settings.Store == nil {
		return nil, errors.New("portal: settings are required")
	}
	if _, ok := c.Settings.Registry.Def(SettingEnabled); !ok {
		return nil, errors.New("portal: the portal settings are not registered")
	}
	s := &Service{store: c.Store, births: c.BirthDates, gate: c.Gate, writer: c.Writer, clock: c.Clock,
		settings: c.Settings, booker: c.Booker, purposes: c.Purposes}
	if s.clock == nil {
		s.clock = time.Now
	}
	return s, nil
}

func event(tenantID, actor, action, objectType, objectID, outcome string) audit.Event {
	return audit.Event{TenantID: tenantID, ActorUserID: actor, Action: action,
		ObjectType: objectType, ObjectID: objectID, Outcome: outcome, Source: auditSource}
}

// record writes events, all of one clinic, to the chain.
func (s *Service) record(ctx context.Context, events ...audit.Event) error {
	if err := s.writer.RecordBatch(ctx, events); err != nil {
		return ErrInternal
	}
	return nil
}

// allowed asks the gate; no gate, or an actor without a clinic or user,
// is refused.
func (s *Service) allowed(ctx context.Context, a authz.Actor, op StaffOp, clientID string) (bool, error) {
	if s.gate == nil || !ids.IsUUID(a.TenantID) || !ids.IsUUID(a.UserID) || a.Disabled {
		return false, nil
	}
	return s.gate.Allow(ctx, a, op, clientID)
}

// gateStaff runs the gate and audits a refusal or failure under action.
// It returns nil when the actor may go on.
func (s *Service) gateStaff(ctx context.Context, a authz.Actor, op StaffOp, clientID, action, objectType, objectID string) error {
	if !ids.IsUUID(a.TenantID) {
		return ErrForbidden
	}
	ok, err := s.allowed(ctx, a, op, clientID)
	if err != nil {
		_ = s.record(ctx, event(a.TenantID, a.UserID, action, objectType, objectID, OutcomeError))
		return ErrInternal
	}
	if !ok {
		_ = s.record(ctx, event(a.TenantID, a.UserID, action, objectType, objectID, OutcomeDenied))
		return ErrForbidden
	}
	return nil
}

// Submission returns the clinic's submission id, answers opened, to an actor
// the gate allows for its client. Every read is audited; a read that cannot
// be audited returns nothing.
// Clinical layer (plan v2): intake, moves there; wording left as is.
func (s *Service) Submission(ctx context.Context, a authz.Actor, id string) (Submission, error) {
	if !ids.IsUUID(a.TenantID) {
		return Submission{}, ErrForbidden
	}
	sub, err := s.store.SubmissionByID(ctx, a.TenantID, id)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalid) {
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditSubmissionRead, ObjectSubmission, "", OutcomeNotFound))
		return Submission{}, ErrMissing
	}
	if err != nil {
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditSubmissionRead, ObjectSubmission, "", OutcomeError))
		return Submission{}, ErrInternal
	}
	if err := s.gateStaff(ctx, a, OpReadSubmission, sub.ClientID, AuditSubmissionRead, ObjectSubmission, sub.ID); err != nil {
		return Submission{}, err
	}
	if err := s.record(ctx, event(a.TenantID, a.UserID, AuditSubmissionRead, ObjectSubmission, sub.ID, OutcomeAllowed)); err != nil {
		return Submission{}, err
	}
	return sub, nil
}

// RequestBooking saves a requester's ask for a slot with one of the business's
// staff, pending a decision. ID, TenantID, Status, CreatedAt, DecidedBy,
// DecidedAt and Synthetic are set here; whatever the caller put there is
// replaced. A request that fails CheckBookingRequest, or names a staff member
// the business does not have, is ErrBadRequest.
func (s *Service) RequestBooking(ctx context.Context, tenantID string, b BookingRequest) (BookingRequest, error) {
	if !ids.IsUUID(tenantID) {
		return BookingRequest{}, ErrBadRequest
	}
	id, err := ids.NewUUID()
	if err != nil {
		return BookingRequest{}, ErrInternal
	}
	if !s.SelfBookingEnabled(ctx, tenantID) {
		_ = s.record(ctx, event(tenantID, "", AuditBookingRequested, ObjectBooking, id, ReasonPortalOff))
		return BookingRequest{}, ErrMissing
	}
	b.ID, b.TenantID, b.Status, b.CreatedAt = id, tenantID, StatusPending, s.clock()
	b.DecidedBy, b.DecidedAt, b.Synthetic = "", nil, true
	b, err = CheckBookingRequest(b)
	if err != nil {
		_ = s.record(ctx, event(tenantID, "", AuditBookingRequested, ObjectBooking, id, OutcomeDenied))
		return BookingRequest{}, ErrBadRequest
	}
	if err := s.record(ctx, event(tenantID, "", AuditBookingRequested, ObjectBooking, id, OutcomeAllowed)); err != nil {
		return BookingRequest{}, err
	}
	if err := s.store.InsertBookingRequest(ctx, b); err != nil {
		if errors.Is(err, ErrNotFound) {
			_ = s.record(ctx, event(tenantID, "", AuditBookingRequested, ObjectBooking, id, OutcomeDenied))
			return BookingRequest{}, ErrBadRequest
		}
		_ = s.record(ctx, event(tenantID, "", AuditBookingRequested, ObjectBooking, id, OutcomeError))
		return BookingRequest{}, ErrInternal
	}
	return b, nil
}

// pendingForDecision loads the business's request id for a decision by an
// actor the gate allows, and refuses one already decided with ErrConflict.
func (s *Service) pendingForDecision(ctx context.Context, a authz.Actor, id string) (BookingRequest, error) {
	if !ids.IsUUID(a.TenantID) {
		return BookingRequest{}, ErrForbidden
	}
	b, err := s.store.BookingRequestByID(ctx, a.TenantID, id)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalid) {
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditBookingDecided, ObjectBooking, "", OutcomeNotFound))
		return BookingRequest{}, ErrMissing
	}
	if err != nil {
		return BookingRequest{}, ErrInternal
	}
	if err := s.gateStaff(ctx, a, OpDecideBooking, "", AuditBookingDecided, ObjectBooking, b.ID); err != nil {
		return BookingRequest{}, err
	}
	if b.Status != StatusPending {
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditBookingDecided, ObjectBooking, b.ID, OutcomeDenied))
		return BookingRequest{}, ErrConflict
	}
	return b, nil
}

// DeclineBooking declines the business's pending request id, by an actor the
// gate allows. A request already decided is ErrConflict. The audit outcome
// is the new status.
func (s *Service) DeclineBooking(ctx context.Context, a authz.Actor, id string) error {
	b, err := s.pendingForDecision(ctx, a, id)
	if err != nil {
		return err
	}
	if err := s.record(ctx, event(a.TenantID, a.UserID, AuditBookingDecided, ObjectBooking, b.ID, StatusDeclined)); err != nil {
		return err
	}
	err = s.store.DecideBookingRequest(ctx, a.TenantID, b.ID, StatusDeclined, a.UserID, "", s.clock())
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrBadTransition):
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditBookingDecided, ObjectBooking, b.ID, OutcomeDenied))
		return ErrConflict
	default:
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditBookingDecided, ObjectBooking, b.ID, OutcomeError))
		return ErrInternal
	}
}

// OutcomeSlotTaken is the audit outcome of a confirmation refused because
// the slot is no longer free.
const OutcomeSlotTaken = "slot_taken"

// ConfirmBooking confirms the business's pending request id for customerID, by
// an actor the gate allows: it books the appointment through the Booker, as
// that actor, then marks the request confirmed with the appointment's id.
// A slot no longer free is ErrConflict and the request stays pending; a
// customer or slot the actor may not book is ErrBadRequest; a request already
// decided is ErrConflict. If the request was decided by someone else while
// booking, the new appointment is cancelled again.
func (s *Service) ConfirmBooking(ctx context.Context, a authz.Actor, id, customerID string) (BookingRequest, error) {
	b, err := s.pendingForDecision(ctx, a, id)
	if err != nil {
		return BookingRequest{}, err
	}
	deny := func(outcome string, ret error) (BookingRequest, error) {
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditBookingDecided, ObjectBooking, b.ID, outcome))
		return BookingRequest{}, ret
	}
	if s.booker == nil {
		return deny(OutcomeDenied, ErrForbidden)
	}
	if !ids.IsUUID(customerID) {
		return deny(OutcomeDenied, ErrBadRequest)
	}
	apptID, err := ids.NewUUID()
	if err != nil {
		return BookingRequest{}, ErrInternal
	}
	switch err := s.booker.Book(ctx, a, b, customerID, apptID); {
	case err == nil:
	case errors.Is(err, ErrConflict):
		return deny(OutcomeSlotTaken, ErrConflict)
	case errors.Is(err, ErrBadRequest):
		return deny(OutcomeDenied, ErrBadRequest)
	default:
		return deny(OutcomeError, ErrInternal)
	}
	undo := func(outcome string, ret error) (BookingRequest, error) {
		_ = s.booker.Cancel(ctx, a, apptID)
		return deny(outcome, ret)
	}
	if err := s.record(ctx, event(a.TenantID, a.UserID, AuditBookingDecided, ObjectBooking, b.ID, StatusConfirmed)); err != nil {
		_ = s.booker.Cancel(ctx, a, apptID)
		return BookingRequest{}, err
	}
	now := s.clock()
	err = s.store.DecideBookingRequest(ctx, a.TenantID, b.ID, StatusConfirmed, a.UserID, apptID, now)
	switch {
	case err == nil:
	case errors.Is(err, ErrBadTransition):
		return undo(OutcomeDenied, ErrConflict)
	default:
		return undo(OutcomeError, ErrInternal)
	}
	b.Status, b.DecidedBy, b.DecidedAt, b.AppointmentID = StatusConfirmed, a.UserID, timePtr(micro(now)), apptID
	return b, nil
}

// SubmissionStatus is what staff who may not read answers see of a
// submission: that it came in, and when.
// Clinical layer (plan v2): intake, moves there; wording left as is.
type SubmissionStatus struct {
	ID          string
	ClientID    string
	FormID      string
	FormVersion int
	SubmittedAt time.Time
}

// SubmissionStatuses lists the clinic's submissions for clientID, oldest
// first, without answers, to an actor the gate allows OpListSubmissions for
// that client. The list is audited.
// Clinical layer (plan v2): intake, moves there; wording left as is.
func (s *Service) SubmissionStatuses(ctx context.Context, a authz.Actor, clientID string) ([]SubmissionStatus, error) {
	if !ids.IsUUID(a.TenantID) {
		return nil, ErrForbidden
	}
	if !ids.IsUUID(clientID) {
		return nil, ErrBadRequest
	}
	if err := s.gateStaff(ctx, a, OpListSubmissions, clientID, AuditSubmissionList, ObjectSubmission, ""); err != nil {
		return nil, err
	}
	subs, err := s.store.SubmissionsForClient(ctx, a.TenantID, clientID)
	if err != nil {
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditSubmissionList, ObjectSubmission, "", OutcomeError))
		return nil, ErrInternal
	}
	if err := s.record(ctx, event(a.TenantID, a.UserID, AuditSubmissionList, ObjectSubmission, "", OutcomeAllowed)); err != nil {
		return nil, err
	}
	out := make([]SubmissionStatus, 0, len(subs))
	for _, sub := range subs {
		out = append(out, SubmissionStatus{ID: sub.ID, ClientID: sub.ClientID, FormID: sub.FormID,
			FormVersion: sub.FormVersion, SubmittedAt: sub.SubmittedAt})
	}
	return out, nil
}

// BookingRequests lists the business's booking requests with status (empty
// for all), oldest first, requester included, to an actor the gate allows
// OpListBookings. The list is audited.
func (s *Service) BookingRequests(ctx context.Context, a authz.Actor, status string) ([]BookingRequest, error) {
	if !ids.IsUUID(a.TenantID) {
		return nil, ErrForbidden
	}
	if !ValidStatusFilter(status) {
		return nil, ErrBadRequest
	}
	if err := s.gateStaff(ctx, a, OpListBookings, "", AuditBookingList, ObjectBooking, ""); err != nil {
		return nil, err
	}
	list, err := s.store.BookingRequests(ctx, a.TenantID, status)
	if err != nil {
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditBookingList, ObjectBooking, "", OutcomeError))
		return nil, ErrInternal
	}
	if err := s.record(ctx, event(a.TenantID, a.UserID, AuditBookingList, ObjectBooking, "", OutcomeAllowed)); err != nil {
		return nil, err
	}
	return list, nil
}

// Forms lists the clinic's forms, by name then version, to an actor the
// gate allows OpListForms.
// Clinical layer (plan v2): intake, moves there; wording left as is.
func (s *Service) Forms(ctx context.Context, a authz.Actor) ([]Form, error) {
	if !ids.IsUUID(a.TenantID) {
		return nil, ErrForbidden
	}
	ok, err := s.allowed(ctx, a, OpListForms, "")
	if err != nil {
		return nil, ErrInternal
	}
	if !ok {
		return nil, ErrForbidden
	}
	forms, err := s.store.Forms(ctx, a.TenantID)
	if err != nil {
		return nil, ErrInternal
	}
	return forms, nil
}

// AddForm saves a new form version for the actor's clinic, by an actor the
// gate allows OpAddForm. ID, TenantID, CreatedAt and Synthetic are set here.
// A form that fails CheckForm, or repeats a name and version, is
// ErrBadRequest.
// Clinical layer (plan v2): intake, moves there; wording left as is.
func (s *Service) AddForm(ctx context.Context, a authz.Actor, f Form) (Form, error) {
	id, err := ids.NewUUID()
	if err != nil {
		return Form{}, ErrInternal
	}
	if err := s.gateStaff(ctx, a, OpAddForm, "", AuditFormAdded, ObjectForm, id); err != nil {
		return Form{}, err
	}
	f.ID, f.TenantID, f.CreatedAt, f.Synthetic = id, a.TenantID, s.clock(), true
	f, err = CheckForm(f)
	if err != nil {
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditFormAdded, ObjectForm, id, OutcomeDenied))
		return Form{}, ErrBadRequest
	}
	if err := s.record(ctx, event(a.TenantID, a.UserID, AuditFormAdded, ObjectForm, id, OutcomeAllowed)); err != nil {
		return Form{}, err
	}
	if err := s.store.InsertForm(ctx, f); err != nil {
		outcome, ret := OutcomeError, error(ErrInternal)
		if errors.Is(err, ErrDuplicate) {
			outcome, ret = OutcomeDenied, ErrBadRequest
		}
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditFormAdded, ObjectForm, id, outcome))
		return Form{}, ret
	}
	return f, nil
}

// EnsureForm adds f to the actor's clinic unless the clinic already has a
// form with its name and version, which it then returns unchanged. It is
// AddForm made safe to repeat, for seeding.
// Clinical layer (plan v2): intake, moves there; wording left as is.
func (s *Service) EnsureForm(ctx context.Context, a authz.Actor, f Form) (Form, error) {
	forms, err := s.Forms(ctx, a)
	if err != nil {
		return Form{}, err
	}
	name := strings.TrimSpace(f.Name)
	for _, have := range forms {
		if have.Name == name && have.Version == f.Version {
			return have, nil
		}
	}
	return s.AddForm(ctx, a, f)
}
