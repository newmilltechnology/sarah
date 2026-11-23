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

// BirthDates gives the date of birth on file for a client, so this package
// never reaches into the Client Record module. A client with no date on
// file returns the zero time and no error.
// Clinical layer (plan v2): intake, moves there; wording left as is.
type BirthDates interface {
	BirthDate(ctx context.Context, tenantID, clientID string) (time.Time, error)
}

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
		settings: c.Settings, booker: c.Booker}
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

// MakeLink makes a single-use intake link for clientID to the clinic.s form
// formID and returns its token, once, with the link. A form the clinic does
// not have is ErrBadRequest. The token is never stored or shown again; a lost token
// means a new link. A lifetime of zero is the clinic's setting
// (portal.link_lifetime_days); a lifetime given may not exceed
// MaxLinkLifetime. Only an actor the gate allows makes a link.
// Clinical layer (plan v2): intake, moves there; wording left as is.
func (s *Service) MakeLink(ctx context.Context, a authz.Actor, clientID, formID string, lifetime time.Duration) (string, Link, error) {
	linkID, err := ids.NewUUID()
	if err != nil {
		return "", Link{}, ErrInternal
	}
	if err := s.gateStaff(ctx, a, OpMakeLink, clientID, AuditLinkMade, ObjectLink, linkID); err != nil {
		return "", Link{}, err
	}
	if lifetime == 0 {
		if lifetime, err = s.linkLifetime(ctx, a.TenantID); err != nil {
			_ = s.record(ctx, event(a.TenantID, a.UserID, AuditLinkMade, ObjectLink, linkID, OutcomeError))
			return "", Link{}, ErrInternal
		}
	}
	token, hash, err := NewToken()
	if err != nil {
		return "", Link{}, ErrInternal
	}
	now := s.clock()
	l, err := CheckLink(Link{
		ID: linkID, TenantID: a.TenantID, ClientID: clientID, FormID: formID, Purpose: PurposeIntake, TokenHash: hash,
		CreatedBy: a.UserID, CreatedAt: now, ExpiresAt: now.Add(lifetime), Synthetic: true,
	})
	if err != nil || lifetime < 0 {
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditLinkMade, ObjectLink, linkID, OutcomeDenied))
		return "", Link{}, ErrBadRequest
	}
	if err := s.record(ctx, event(a.TenantID, a.UserID, AuditLinkMade, ObjectLink, linkID, OutcomeAllowed)); err != nil {
		return "", Link{}, err
	}
	if err := s.store.InsertLink(ctx, l); err != nil {
		if errors.Is(err, ErrNotFound) {
			_ = s.record(ctx, event(a.TenantID, a.UserID, AuditLinkMade, ObjectLink, linkID, OutcomeDenied))
			return "", Link{}, ErrBadRequest
		}
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditLinkMade, ObjectLink, linkID, OutcomeError))
		return "", Link{}, ErrInternal
	}
	l.TokenHash = nil
	return token, l, nil
}

// open finds the clinic's link for token and refuses one that cannot be
// used, auditing the real reason. Every refusal is ErrLinkRefused.
func (s *Service) open(ctx context.Context, tenantID, token string, now time.Time) (Link, error) {
	if !ids.IsUUID(tenantID) {
		return Link{}, ErrLinkRefused
	}
	if !s.Enabled(ctx, tenantID) {
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, ObjectLink, "", ReasonPortalOff))
		return Link{}, ErrLinkRefused
	}
	hash, ok := HashToken(token)
	if !ok {
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, ObjectLink, "", ReasonNotFound))
		return Link{}, ErrLinkRefused
	}
	l, err := s.store.LinkByTokenHash(ctx, tenantID, hash)
	if errors.Is(err, ErrNotFound) {
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, ObjectLink, "", ReasonNotFound))
		return Link{}, ErrLinkRefused
	}
	if err != nil {
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, ObjectLink, "", OutcomeError))
		return Link{}, ErrInternal
	}
	if reason := l.State(now); reason != ReasonOK {
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, ObjectLink, l.ID, reason))
		return Link{}, ErrLinkRefused
	}
	l.TokenHash = nil
	return l, nil
}

// Check reports whether token opens a usable link of the clinic now: found,
// not expired, not used, not locked, not revoked. Every failure is
// ErrLinkRefused; the audit chain records which. A link that passes is not
// audited here: CheckBirthDate audits every try.
// Clinical layer (plan v2): intake, moves there; wording left as is.
func (s *Service) Check(ctx context.Context, tenantID, token string) (Link, error) {
	return s.open(ctx, tenantID, token, s.clock())
}

// CheckBirthDate checks token as Check does, then the date of birth the
// client gave against the one on file, by year, month and day. A wrong date
// counts against the link, and the try that reaches the limit locks it.
// Every try is audited; every refusal is ErrLinkRefused.
// Clinical layer (plan v2): intake, moves there; wording left as is.
func (s *Service) CheckBirthDate(ctx context.Context, tenantID, token string, birthDate time.Time) (Link, error) {
	return s.checkBirthDate(ctx, tenantID, token, birthDate, s.clock())
}

func (s *Service) checkBirthDate(ctx context.Context, tenantID, token string, birthDate, now time.Time) (Link, error) {
	l, err := s.open(ctx, tenantID, token, now)
	if err != nil {
		return Link{}, err
	}
	if !s.BirthDateCheckOn(ctx, tenantID) {
		if err := s.record(ctx, event(tenantID, "", AuditLinkCheck, ObjectLink, l.ID, ReasonCheckOff)); err != nil {
			return Link{}, err
		}
		return l, nil
	}
	onFile, err := s.births.BirthDate(ctx, tenantID, l.ClientID)
	if err != nil {
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, ObjectLink, l.ID, OutcomeError))
		return Link{}, ErrInternal
	}
	if onFile.IsZero() {
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, ObjectLink, l.ID, ReasonNoBirthDate))
		return Link{}, ErrLinkRefused
	}
	if !birthDate.IsZero() && sameDate(birthDate, onFile) {
		if err := s.record(ctx, event(tenantID, "", AuditLinkCheck, ObjectLink, l.ID, ReasonOK)); err != nil {
			return Link{}, err
		}
		return l, nil
	}
	lockAt, err := s.lockAfter(ctx, tenantID)
	if err != nil {
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, ObjectLink, l.ID, OutcomeError))
		return Link{}, ErrInternal
	}
	_, locked, err := s.store.RecordFailedCheck(ctx, tenantID, l.ID, now, lockAt)
	switch {
	case errors.Is(err, ErrLinkUnusable), errors.Is(err, ErrNotFound):
		// Another try used or locked the link since it was read.
	case err != nil:
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, ObjectLink, l.ID, OutcomeError))
		return Link{}, ErrInternal
	}
	events := []audit.Event{event(tenantID, "", AuditLinkCheck, ObjectLink, l.ID, ReasonWrongBirthDate)}
	if locked {
		events = append(events, event(tenantID, "", AuditLinkLocked, ObjectLink, l.ID, OutcomeAllowed))
	}
	_ = s.record(ctx, events...)
	return Link{}, ErrLinkRefused
}

// Submit checks token and the date of birth as CheckBirthDate does, checks
// answers against the link's form, then uses the link and stores
// the answers sealed, all or nothing: one submission per link. The use and
// the submission are audited before they are stored; nothing is stored if
// that record cannot be written. Answers that fail the form are
// ErrBadRequest; call Form.Validate first to learn which field.
// Clinical layer (plan v2): intake, moves there; wording left as is.
func (s *Service) Submit(ctx context.Context, tenantID, token string, birthDate time.Time, answers Answers) (Submission, error) {
	now := s.clock()
	l, err := s.checkBirthDate(ctx, tenantID, token, birthDate, now)
	if err != nil {
		return Submission{}, err
	}
	subID, err := ids.NewUUID()
	if err != nil {
		return Submission{}, ErrInternal
	}
	deny := func(outcome string, ret error) (Submission, error) {
		_ = s.record(ctx, event(tenantID, "", AuditSubmissionStored, ObjectSubmission, subID, outcome))
		return Submission{}, ret
	}
	form, err := s.store.FormByID(ctx, tenantID, l.FormID)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalid) {
		return deny(OutcomeDenied, ErrBadRequest)
	}
	if err != nil {
		return deny(OutcomeError, ErrInternal)
	}
	clean, err := form.Validate(answers)
	if err != nil {
		return deny(OutcomeDenied, ErrBadRequest)
	}
	sub, err := CheckSubmission(Submission{
		ID: subID, TenantID: tenantID, LinkID: l.ID, ClientID: l.ClientID, FormID: form.ID,
		FormVersion: form.Version, Answers: clean, SubmittedAt: now, Synthetic: true,
	})
	if err != nil {
		return deny(OutcomeDenied, ErrBadRequest)
	}
	if err := s.record(ctx,
		event(tenantID, "", AuditLinkUsed, ObjectLink, l.ID, OutcomeAllowed),
		event(tenantID, "", AuditSubmissionStored, ObjectSubmission, subID, OutcomeAllowed),
	); err != nil {
		return Submission{}, err
	}
	err = s.store.Submit(ctx, sub)
	switch {
	case err == nil:
		return sub, nil
	case errors.Is(err, ErrLinkUnusable):
		_ = s.record(ctx, event(tenantID, "", AuditLinkUsed, ObjectLink, l.ID, ReasonUsed))
		return deny(OutcomeDenied, ErrLinkRefused)
	default:
		return deny(OutcomeError, ErrInternal)
	}
}

// RevokeLink revokes the clinic's link linkID. Only an actor the gate allows
// for the link's client revokes it.
// Clinical layer (plan v2): intake, moves there; wording left as is.
func (s *Service) RevokeLink(ctx context.Context, a authz.Actor, linkID string) error {
	if !ids.IsUUID(a.TenantID) {
		return ErrForbidden
	}
	l, err := s.store.LinkByID(ctx, a.TenantID, linkID)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalid) {
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditLinkRevoked, ObjectLink, "", OutcomeNotFound))
		return ErrMissing
	}
	if err != nil {
		return ErrInternal
	}
	if err := s.gateStaff(ctx, a, OpRevokeLink, l.ClientID, AuditLinkRevoked, ObjectLink, l.ID); err != nil {
		return err
	}
	if err := s.record(ctx, event(a.TenantID, a.UserID, AuditLinkRevoked, ObjectLink, l.ID, OutcomeAllowed)); err != nil {
		return err
	}
	if err := s.store.RevokeLink(ctx, a.TenantID, l.ID, s.clock()); err != nil {
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditLinkRevoked, ObjectLink, l.ID, OutcomeError))
		return ErrInternal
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

// LinkForm returns the form of a link that Check, CheckBirthDate or Submit
// returned, for the page that shows it. The form is clinic configuration,
// not PHI; reading it is not audited.
// Clinical layer (plan v2): intake, moves there; wording left as is.
func (s *Service) LinkForm(ctx context.Context, l Link) (Form, error) {
	f, err := s.store.FormByID(ctx, l.TenantID, l.FormID)
	if err != nil {
		return Form{}, ErrInternal
	}
	return f, nil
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

// LinkStatus is what staff see of a link: never its token or hash.
// Clinical layer (plan v2): intake, moves there; wording left as is.
type LinkStatus struct {
	ID        string
	ClientID  string
	FormID    string
	CreatedAt time.Time
	ExpiresAt time.Time
	// State is ReasonOK ("allowed") for an open link, else why it cannot
	// be used: used, locked, revoked or expired.
	State string
}

// Links lists the clinic's links for clientID, oldest first, to an actor
// the gate allows OpRevokeLink for that client. The list is audited.
// Clinical layer (plan v2): intake, moves there; wording left as is.
func (s *Service) Links(ctx context.Context, a authz.Actor, clientID string) ([]LinkStatus, error) {
	if !ids.IsUUID(a.TenantID) {
		return nil, ErrForbidden
	}
	if !ids.IsUUID(clientID) {
		return nil, ErrBadRequest
	}
	if err := s.gateStaff(ctx, a, OpRevokeLink, clientID, AuditLinkList, ObjectLink, ""); err != nil {
		return nil, err
	}
	links, err := s.store.LinksForClient(ctx, a.TenantID, clientID)
	if err != nil {
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditLinkList, ObjectLink, "", OutcomeError))
		return nil, ErrInternal
	}
	if err := s.record(ctx, event(a.TenantID, a.UserID, AuditLinkList, ObjectLink, "", OutcomeAllowed)); err != nil {
		return nil, err
	}
	now := s.clock()
	out := make([]LinkStatus, 0, len(links))
	for _, l := range links {
		out = append(out, LinkStatus{ID: l.ID, ClientID: l.ClientID, FormID: l.FormID, CreatedAt: l.CreatedAt,
			ExpiresAt: l.ExpiresAt, State: l.State(now)})
	}
	return out, nil
}
