package classes

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
)

// Audit object types and actions. Events carry ids only.
const (
	ObjectClass   = "classes.class"
	ObjectSession = "classes.session"
	ObjectSeat    = "classes.seat"

	ActCreate   = ".create"
	ActUpdate   = ".update"
	ActSchedule = ".schedule"
	ActCancel   = ".cancel"
	ActBook     = ".book"
	ActMark     = ".mark"
	ActFill     = ".fill"
	ActView     = ".view"
	ActRefused  = ".refused"

	OutcomeAllowed = "allowed"
	OutcomeDenied  = "denied"
	OutcomeError   = "error"

	auditSource    = "classes"
	customerSource = "classes:customer"
)

// Customers checks that the actor may see the customer: the customers
// module's own read rule. Any error refuses.
type Customers func(ctx context.Context, a authz.Actor, customerID string) error

// Staff checks that a user may teach: an active staff member of the
// business in a teaching role. Any error refuses.
type Staff func(ctx context.Context, tenantID, userID string) error

// ActsFor checks that one customer (a guardian) may book for another
// (the attendee). Any error refuses.
type ActsFor func(ctx context.Context, tenantID, guardianID, attendeeID string) error

// Eligible checks an attendee against a class's level reference. Any
// error refuses with not_eligible.
type Eligible func(ctx context.Context, tenantID, attendeeID, levelRef string) error

// Deps is what the service needs.
type Deps struct {
	Store     Store
	Writer    *audit.Writer
	Customers Customers
	Staff     Staff
	// ActsFor is nil until core wires a guardian link: a customer then
	// books only for themself.
	ActsFor ActsFor
	// Eligible is nil until core wires a level source: a class with a
	// level reference then takes no booking, since its level cannot be
	// checked.
	Eligible Eligible
	Now      func() time.Time
	// Today is the business's calendar date; its location is the
	// business's time zone.
	Today func() time.Time
	Kick  func(tenantID string)
	// Teachers may be instructors and see their own sessions; nil is
	// admin, front desk, clinician and maintenance technician.
	Teachers func(authz.Role) bool
}

// Service is classes and their rosters.
type Service struct{ d Deps }

// New returns a Service.
func New(d Deps) (*Service, error) {
	if d.Store == nil || d.Writer == nil || d.Customers == nil || d.Staff == nil || d.Now == nil || d.Today == nil {
		return nil, errors.New("classes: incomplete deps")
	}
	if d.Teachers == nil {
		d.Teachers = DefaultTeachers
	}
	return &Service{d: d}, nil
}

// DefaultTeachers are the roles that may teach.
func DefaultTeachers(r authz.Role) bool {
	return r == authz.RoleAdmin || r == authz.RoleFrontDesk || r == authz.RoleClinician || r == authz.RoleMaintenanceTech ||
		r == authz.RoleInstructor || r == authz.RoleTrainer
}

func signedIn(a authz.Actor) bool {
	return ids.IsUUID(a.TenantID) && ids.IsUUID(a.UserID) && !a.Disabled && a.MFAVerified && authz.KnownRole(a.Role)
}

func office(a authz.Actor) bool {
	return signedIn(a) && (a.Role == authz.RoleAdmin || a.Role == authz.RoleFrontDesk)
}

func admin(a authz.Actor) bool { return signedIn(a) && a.Role == authz.RoleAdmin }

func (s *Service) teacher(a authz.Actor) bool { return signedIn(a) && s.d.Teachers(a.Role) }

func teaches(c Class, userID string) bool {
	for _, id := range c.StaffIDs {
		if id == userID {
			return true
		}
	}
	return false
}

func (s *Service) now() time.Time { return s.d.Now().UTC().Truncate(time.Microsecond) }

func (s *Service) ev(tenantID, userID, source, object, act, id, outcome string) audit.Event {
	e := audit.Event{TenantID: tenantID, ActorUserID: userID, Action: object + act, ObjectType: object, ObjectID: id,
		Outcome: outcome, Source: source, At: s.now()}
	if !ids.IsUUID(userID) {
		e.ActorUserID = ""
	}
	if !ids.IsUUID(id) {
		e.ObjectID = ""
	}
	return e
}

func (s *Service) evA(a authz.Actor, object, act, id, outcome string) audit.Event {
	return s.ev(a.TenantID, a.UserID, auditSource, object, act, id, outcome)
}

func (s *Service) record(ctx context.Context, e audit.Event) error {
	if !ids.IsUUID(e.TenantID) {
		return ErrInternal
	}
	if err := s.d.Writer.Record(ctx, e); err != nil {
		return ErrInternal
	}
	return nil
}

func (s *Service) recordA(ctx context.Context, a authz.Actor, object, act, id, outcome string) error {
	return s.record(ctx, s.evA(a, object, act, id, outcome))
}

func (s *Service) refuseE(ctx context.Context, e audit.Event, cause error) error {
	if !ids.IsUUID(e.TenantID) {
		return cause
	}
	if err := s.record(ctx, e); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

func (s *Service) refuse(ctx context.Context, a authz.Actor, object, id string, cause error) error {
	return s.refuseE(ctx, s.evA(a, object, ActRefused, id, OutcomeDenied), cause)
}

func (s *Service) kick(tenantID string) {
	if s.d.Kick != nil {
		s.d.Kick(tenantID)
	}
}

func storeErr(err error) error {
	for _, e := range []error{ErrConflict, ErrNotFound} {
		if errors.Is(err, e) {
			return e
		}
	}
	return ErrInternal
}

func newID() (string, error) {
	id, err := ids.NewUUID()
	if err != nil {
		return "", ErrInternal
	}
	return id, nil
}

func text(t string, max int, required bool) (string, bool) {
	t = strings.TrimSpace(t)
	if (required && t == "") || !utf8.ValidString(t) || utf8.RuneCountInString(t) > max || strings.ContainsAny(t, "\x00\r\n\t") {
		return "", false
	}
	return t, true
}

// ClassInput is a class's own fields.
type ClassInput struct {
	Title    string   `json:"title"`
	Location string   `json:"location"`
	StaffIDs []string `json:"staff_ids"`
	Capacity int      `json:"capacity"`
	PerStaff int      `json:"per_staff"`
	LevelRef string   `json:"level_ref"`
	Active   bool     `json:"active"`
}

func (s *Service) checkClass(ctx context.Context, tenantID string, in ClassInput) (ClassInput, bool) {
	title, ok1 := text(in.Title, MaxTitleLen, true)
	loc, ok2 := text(in.Location, MaxLocationLen, false)
	if !ok1 || !ok2 || in.Capacity < 1 || in.Capacity > MaxCapacity || in.PerStaff < 0 || in.PerStaff > MaxPerStaff ||
		len(in.StaffIDs) > MaxStaff || (in.LevelRef != "" && !ids.IsUUID(in.LevelRef)) {
		return in, false
	}
	seen := map[string]bool{}
	staff := []string{}
	for _, id := range in.StaffIDs {
		if !ids.IsUUID(id) || seen[id] {
			return in, false
		}
		if err := s.d.Staff(ctx, tenantID, id); err != nil {
			return in, false
		}
		seen[id] = true
		staff = append(staff, id)
	}
	in.Title, in.Location, in.StaffIDs = title, loc, staff
	return in, true
}

// CreateClass adds a class, active. Admin only.
func (s *Service) CreateClass(ctx context.Context, a authz.Actor, in ClassInput) (Class, error) {
	if !admin(a) {
		return Class{}, s.refuse(ctx, a, ObjectClass, "", ErrForbidden)
	}
	in, ok := s.checkClass(ctx, a.TenantID, in)
	if !ok {
		return Class{}, ErrInvalid
	}
	id, err := newID()
	if err != nil {
		return Class{}, err
	}
	at := s.now()
	c := Class{ID: id, TenantID: a.TenantID, Title: in.Title, Location: in.Location, StaffIDs: in.StaffIDs, Capacity: in.Capacity,
		PerStaff: in.PerStaff, LevelRef: in.LevelRef, Active: true, Version: 1, CreatedAt: at, UpdatedAt: at}
	if err := s.d.Store.InsertClass(ctx, c, s.evA(a, ObjectClass, ActCreate, id, OutcomeAllowed)); err != nil {
		_ = s.recordA(ctx, a, ObjectClass, ActCreate, id, OutcomeError)
		return Class{}, ErrInternal
	}
	s.kick(a.TenantID)
	return c, nil
}

func (s *Service) loadClass(ctx context.Context, tenantID, id string) (Class, error) {
	if !ids.IsUUID(id) {
		return Class{}, ErrNotFound
	}
	c, err := s.d.Store.Class(ctx, tenantID, id)
	if err != nil {
		return Class{}, storeErr(err)
	}
	return c, nil
}

// UpdateClass changes a class's fields, active included. Seats already
// taken stay when the cap falls; a cap that rises books no one until the
// office fills a session. Admin only.
func (s *Service) UpdateClass(ctx context.Context, a authz.Actor, id string, version int, in ClassInput) (Class, error) {
	if !admin(a) {
		return Class{}, s.refuse(ctx, a, ObjectClass, id, ErrForbidden)
	}
	c, err := s.loadClass(ctx, a.TenantID, id)
	if err != nil {
		return Class{}, err
	}
	if c.Version != version {
		return Class{}, ErrConflict
	}
	in, ok := s.checkClass(ctx, a.TenantID, in)
	if !ok {
		return Class{}, ErrInvalid
	}
	c.Title, c.Location, c.StaffIDs, c.Capacity, c.PerStaff, c.LevelRef, c.Active = in.Title, in.Location, in.StaffIDs, in.Capacity,
		in.PerStaff, in.LevelRef, in.Active
	c.Version, c.UpdatedAt = c.Version+1, s.now()
	if err := s.d.Store.UpdateClass(ctx, c, s.evA(a, ObjectClass, ActUpdate, id, OutcomeAllowed)); err != nil {
		_ = s.recordA(ctx, a, ObjectClass, ActUpdate, id, OutcomeError)
		return Class{}, storeErr(err)
	}
	s.kick(a.TenantID)
	return c, nil
}

// Classes is every class, for the office and teachers.
func (s *Service) Classes(ctx context.Context, a authz.Actor) ([]Class, error) {
	if !office(a) && !s.teacher(a) {
		return nil, s.refuse(ctx, a, ObjectClass, "", ErrForbidden)
	}
	out, err := s.d.Store.Classes(ctx, a.TenantID)
	if err != nil {
		return nil, ErrInternal
	}
	if err := s.recordA(ctx, a, ObjectClass, ActView, "", OutcomeAllowed); err != nil {
		return nil, err
	}
	return out, nil
}

// Class is one class, for the office and teachers.
func (s *Service) Class(ctx context.Context, a authz.Actor, id string) (Class, error) {
	if !office(a) && !s.teacher(a) {
		return Class{}, s.refuse(ctx, a, ObjectClass, id, ErrForbidden)
	}
	c, err := s.loadClass(ctx, a.TenantID, id)
	if err != nil {
		return Class{}, err
	}
	if err := s.recordA(ctx, a, ObjectClass, ActView, id, OutcomeAllowed); err != nil {
		return Class{}, err
	}
	return c, nil
}

// ScheduleInput is a run of weekly sessions: the first start, each
// session's length, and how many weeks.
type ScheduleInput struct {
	Start   time.Time `json:"start"`
	Minutes int       `json:"minutes"`
	Weeks   int       `json:"weeks"`
}

// Schedule adds weekly sessions to an active class, at the same local
// time each week in the business's time zone. The office.
func (s *Service) Schedule(ctx context.Context, a authz.Actor, classID string, in ScheduleInput) ([]Session, error) {
	if !office(a) {
		return nil, s.refuse(ctx, a, ObjectClass, classID, ErrForbidden)
	}
	c, err := s.loadClass(ctx, a.TenantID, classID)
	if err != nil {
		return nil, err
	}
	if !c.Active || in.Start.IsZero() || in.Minutes < 1 || in.Minutes > MaxMinutes || in.Weeks < 1 || in.Weeks > MaxWeeks ||
		in.Start.Before(s.now().AddDate(0, 0, -1)) {
		return nil, ErrInvalid
	}
	first := in.Start.In(s.d.Today().Location())
	out := []Session{}
	for i := 0; i < in.Weeks; i++ {
		id, err := newID()
		if err != nil {
			return nil, err
		}
		out = append(out, Session{ID: id, TenantID: a.TenantID, ClassID: classID,
			StartsAt: first.AddDate(0, 0, 7*i).UTC().Truncate(time.Microsecond), Minutes: in.Minutes, Status: SessionScheduled, Version: 1})
	}
	if err := s.d.Store.InsertSessions(ctx, a.TenantID, out, s.evA(a, ObjectClass, ActSchedule, classID, OutcomeAllowed)); err != nil {
		_ = s.recordA(ctx, a, ObjectClass, ActSchedule, classID, OutcomeError)
		return nil, storeErr(err)
	}
	s.kick(a.TenantID)
	return out, nil
}

func (s *Service) loadSession(ctx context.Context, tenantID, id string) (Session, error) {
	if !ids.IsUUID(id) {
		return Session{}, ErrNotFound
	}
	ss, err := s.d.Store.Session(ctx, tenantID, id)
	if err != nil {
		return Session{}, storeErr(err)
	}
	return ss, nil
}

// CancelSession cancels a scheduled session; its seats stay, for the
// record and to tell the attendees. The office.
func (s *Service) CancelSession(ctx context.Context, a authz.Actor, id string, version int) (Session, error) {
	if !office(a) {
		return Session{}, s.refuse(ctx, a, ObjectSession, id, ErrForbidden)
	}
	ss, err := s.loadSession(ctx, a.TenantID, id)
	if err != nil {
		return Session{}, err
	}
	if ss.Version != version || ss.Status != SessionScheduled {
		return Session{}, ErrConflict
	}
	ss.Status, ss.Version = SessionCancelled, ss.Version+1
	if err := s.d.Store.UpdateSession(ctx, ss, s.evA(a, ObjectSession, ActCancel, id, OutcomeAllowed)); err != nil {
		_ = s.recordA(ctx, a, ObjectSession, ActCancel, id, OutcomeError)
		return Session{}, storeErr(err)
	}
	s.kick(a.TenantID)
	return ss, nil
}

func (s *Service) days(from, to string) (time.Time, time.Time, bool) {
	loc := s.d.Today().Location()
	f, err1 := time.ParseInLocation("2006-01-02", from, loc)
	t, err2 := time.ParseInLocation("2006-01-02", to, loc)
	if err1 != nil || err2 != nil || t.Before(f) || t.After(f.AddDate(0, 0, MaxRangeDays)) {
		return time.Time{}, time.Time{}, false
	}
	return f.UTC(), t.AddDate(0, 0, 1).UTC(), true
}

// Sessions are the sessions from one day to another, both included, for
// the office and teachers.
func (s *Service) Sessions(ctx context.Context, a authz.Actor, from, to string) ([]Session, error) {
	if !office(a) && !s.teacher(a) {
		return nil, s.refuse(ctx, a, ObjectSession, "", ErrForbidden)
	}
	f, t, ok := s.days(from, to)
	if !ok {
		return nil, ErrInvalid
	}
	out, err := s.d.Store.Sessions(ctx, a.TenantID, f, t)
	if err != nil {
		return nil, ErrInternal
	}
	if len(out) > MaxSessionsList {
		out = out[:MaxSessionsList]
	}
	if err := s.recordA(ctx, a, ObjectSession, ActView, "", OutcomeAllowed); err != nil {
		return nil, err
	}
	return out, nil
}

// Teaching is the actor's own sessions on a day (today when day is
// empty): those of the classes they teach.
func (s *Service) Teaching(ctx context.Context, a authz.Actor, day string) ([]Session, error) {
	if !s.teacher(a) {
		return nil, s.refuse(ctx, a, ObjectSession, "", ErrForbidden)
	}
	if day == "" {
		day = s.d.Today().Format("2006-01-02")
	}
	f, t, ok := s.days(day, day)
	if !ok {
		return nil, ErrInvalid
	}
	list, err := s.d.Store.Sessions(ctx, a.TenantID, f, t)
	if err != nil {
		return nil, ErrInternal
	}
	mine := map[string]bool{}
	out := []Session{}
	for _, ss := range list {
		ok, seen := mine[ss.ClassID]
		if !seen {
			c, err := s.d.Store.Class(ctx, a.TenantID, ss.ClassID)
			if err != nil {
				return nil, ErrInternal
			}
			ok = teaches(c, a.UserID)
			mine[ss.ClassID] = ok
		}
		if ok {
			out = append(out, ss)
		}
	}
	if err := s.recordA(ctx, a, ObjectSession, ActView, a.UserID, OutcomeAllowed); err != nil {
		return nil, err
	}
	return out, nil
}

// Roster is a session, its class and its seats.
type Roster struct {
	Session Session `json:"session"`
	Class   Class   `json:"class"`
	Cap     int     `json:"cap"`
	Seats   []Seat  `json:"seats"`
}

// sessionFor loads a session and its class for the office or one of the
// class's instructors.
func (s *Service) sessionFor(ctx context.Context, a authz.Actor, id string) (Session, Class, error) {
	if !office(a) && !s.teacher(a) {
		return Session{}, Class{}, s.refuse(ctx, a, ObjectSession, id, ErrForbidden)
	}
	ss, err := s.loadSession(ctx, a.TenantID, id)
	if err != nil {
		return Session{}, Class{}, err
	}
	c, err := s.d.Store.Class(ctx, a.TenantID, ss.ClassID)
	if err != nil {
		return Session{}, Class{}, ErrInternal
	}
	if !office(a) && !teaches(c, a.UserID) {
		return Session{}, Class{}, s.refuse(ctx, a, ObjectSession, id, ErrNotFound)
	}
	return ss, c, nil
}

// Roster is a session's roster, for the office and the class's
// instructors.
func (s *Service) Roster(ctx context.Context, a authz.Actor, sessionID string) (Roster, error) {
	ss, c, err := s.sessionFor(ctx, a, sessionID)
	if err != nil {
		return Roster{}, err
	}
	seats, err := s.d.Store.Roster(ctx, a.TenantID, sessionID)
	if err != nil {
		return Roster{}, ErrInternal
	}
	if err := s.recordA(ctx, a, ObjectSession, ActView, sessionID, OutcomeAllowed); err != nil {
		return Roster{}, err
	}
	return Roster{Session: ss, Class: c, Cap: c.Cap(), Seats: seats}, nil
}

// book takes a seat: the session must be scheduled and not yet started,
// its class active, the attendee eligible for the class's level.
func (s *Service) book(ctx context.Context, tenantID string, ss Session, attendeeID string, st Seat, e audit.Event) (Seat, error) {
	c, err := s.d.Store.Class(ctx, tenantID, ss.ClassID)
	if err != nil {
		return Seat{}, ErrInternal
	}
	if !c.Active || ss.Status != SessionScheduled || !ss.StartsAt.After(s.now()) {
		return Seat{}, ErrConflict
	}
	if c.LevelRef != "" {
		if s.d.Eligible == nil || s.d.Eligible(ctx, tenantID, attendeeID, c.LevelRef) != nil {
			return Seat{}, ErrNotEligible
		}
	}
	id, err := newID()
	if err != nil {
		return Seat{}, err
	}
	at := s.now()
	st.ID, st.TenantID, st.SessionID, st.ClassID, st.AttendeeRef = id, tenantID, ss.ID, ss.ClassID, attendeeID
	st.Version, st.CreatedAt, st.UpdatedAt = 1, at, at
	e.ObjectID = id
	got, err := s.d.Store.Book(ctx, st, c.Cap(), e)
	if err != nil {
		if !errors.Is(err, ErrConflict) {
			e.Outcome = OutcomeError
			_ = s.record(ctx, e)
		}
		return Seat{}, storeErr(err)
	}
	s.kick(tenantID)
	return got, nil
}

// Book takes a seat for a customer: booked while there is room, else on
// the waitlist. The office.
func (s *Service) Book(ctx context.Context, a authz.Actor, sessionID, attendeeID string) (Seat, error) {
	if !office(a) {
		return Seat{}, s.refuse(ctx, a, ObjectSeat, "", ErrForbidden)
	}
	if !ids.IsUUID(attendeeID) {
		return Seat{}, ErrInvalid
	}
	ss, err := s.loadSession(ctx, a.TenantID, sessionID)
	if err != nil {
		return Seat{}, err
	}
	if err := s.d.Customers(ctx, a, attendeeID); err != nil {
		return Seat{}, s.refuse(ctx, a, ObjectSeat, "", ErrNotFound)
	}
	return s.book(ctx, a.TenantID, ss, attendeeID, Seat{BookedBy: a.UserID}, s.evA(a, ObjectSeat, ActBook, "", OutcomeAllowed))
}

// Enrol takes a seat for a customer in every scheduled session of a class
// still to come (a term), booked or waitlisted; sessions the customer
// already holds a seat in are passed over. The office.
func (s *Service) Enrol(ctx context.Context, a authz.Actor, classID, attendeeID string) ([]Seat, error) {
	if !office(a) {
		return nil, s.refuse(ctx, a, ObjectSeat, "", ErrForbidden)
	}
	if !ids.IsUUID(attendeeID) {
		return nil, ErrInvalid
	}
	if _, err := s.loadClass(ctx, a.TenantID, classID); err != nil {
		return nil, err
	}
	if err := s.d.Customers(ctx, a, attendeeID); err != nil {
		return nil, s.refuse(ctx, a, ObjectSeat, "", ErrNotFound)
	}
	list, err := s.d.Store.ClassSessions(ctx, a.TenantID, classID, s.now())
	if err != nil {
		return nil, ErrInternal
	}
	out := []Seat{}
	for _, ss := range list {
		st, err := s.book(ctx, a.TenantID, ss, attendeeID, Seat{BookedBy: a.UserID}, s.evA(a, ObjectSeat, ActBook, "", OutcomeAllowed))
		if errors.Is(err, ErrConflict) {
			continue
		}
		if err != nil {
			return out, err
		}
		out = append(out, st)
	}
	return out, nil
}

// Cancelled is a cancelled seat and the waitlisted seats it freed room
// for.
type Cancelled struct {
	Seat     Seat   `json:"seat"`
	Promoted []Seat `json:"promoted"`
}

func (s *Service) cancel(ctx context.Context, tenantID string, st Seat, e audit.Event) (Cancelled, error) {
	if st.Status != SeatBooked && st.Status != SeatWaiting {
		return Cancelled{}, ErrConflict
	}
	ss, err := s.d.Store.Session(ctx, tenantID, st.SessionID)
	if err != nil {
		return Cancelled{}, ErrInternal
	}
	c, err := s.d.Store.Class(ctx, tenantID, st.ClassID)
	if err != nil {
		return Cancelled{}, ErrInternal
	}
	at := s.now()
	st.Status, st.Version, st.UpdatedAt = SeatCancelled, st.Version+1, at
	cap := c.Cap()
	if ss.Status != SessionScheduled {
		cap = 0
	}
	promoted, err := s.d.Store.CancelSeat(ctx, st, cap, at, e)
	if err != nil {
		if !errors.Is(err, ErrConflict) {
			e.Outcome = OutcomeError
			_ = s.record(ctx, e)
		}
		return Cancelled{}, storeErr(err)
	}
	s.kick(tenantID)
	return Cancelled{Seat: st, Promoted: promoted}, nil
}

func (s *Service) loadSeat(ctx context.Context, tenantID, id string) (Seat, error) {
	if !ids.IsUUID(id) {
		return Seat{}, ErrNotFound
	}
	st, err := s.d.Store.Seat(ctx, tenantID, id)
	if err != nil {
		return Seat{}, storeErr(err)
	}
	return st, nil
}

// CancelSeat cancels a booked or waitlisted seat; a freed seat goes to
// the first on the waitlist. The office.
func (s *Service) CancelSeat(ctx context.Context, a authz.Actor, id string, version int) (Cancelled, error) {
	if !office(a) {
		return Cancelled{}, s.refuse(ctx, a, ObjectSeat, id, ErrForbidden)
	}
	st, err := s.loadSeat(ctx, a.TenantID, id)
	if err != nil {
		return Cancelled{}, err
	}
	if st.Version != version {
		return Cancelled{}, ErrConflict
	}
	return s.cancel(ctx, a.TenantID, st, s.evA(a, ObjectSeat, ActCancel, id, OutcomeAllowed))
}

// Fill books a session's waitlist in order while there is room: after
// its class's cap rises. The office.
func (s *Service) Fill(ctx context.Context, a authz.Actor, sessionID string) ([]Seat, error) {
	if !office(a) {
		return nil, s.refuse(ctx, a, ObjectSession, sessionID, ErrForbidden)
	}
	ss, err := s.loadSession(ctx, a.TenantID, sessionID)
	if err != nil {
		return nil, err
	}
	if ss.Status != SessionScheduled {
		return nil, ErrConflict
	}
	c, err := s.d.Store.Class(ctx, a.TenantID, ss.ClassID)
	if err != nil {
		return nil, ErrInternal
	}
	out, err := s.d.Store.Fill(ctx, a.TenantID, sessionID, c.Cap(), s.now(), s.evA(a, ObjectSession, ActFill, sessionID, OutcomeAllowed))
	if err != nil {
		_ = s.recordA(ctx, a, ObjectSession, ActFill, sessionID, OutcomeError)
		return nil, storeErr(err)
	}
	s.kick(a.TenantID)
	return out, nil
}

// MarkEarly is how long before a session its attendance may be marked.
const MarkEarly = time.Hour

// Mark records a booked seat as attended or missed (or changes the mark),
// from an hour before the session starts. The office or the class's
// instructors.
func (s *Service) Mark(ctx context.Context, a authz.Actor, seatID string, version int, status string) (Seat, error) {
	if !office(a) && !s.teacher(a) {
		return Seat{}, s.refuse(ctx, a, ObjectSeat, seatID, ErrForbidden)
	}
	if status != SeatAttended && status != SeatMissed {
		return Seat{}, ErrInvalid
	}
	st, err := s.loadSeat(ctx, a.TenantID, seatID)
	if err != nil {
		return Seat{}, err
	}
	ss, _, err := s.sessionFor(ctx, a, st.SessionID)
	if err != nil {
		return Seat{}, err
	}
	if st.Version != version || !st.Taken() || ss.Status != SessionScheduled || s.now().Before(ss.StartsAt.Add(-MarkEarly)) {
		return Seat{}, ErrConflict
	}
	st.Status, st.MarkedBy, st.Version, st.UpdatedAt = status, a.UserID, st.Version+1, s.now()
	if err := s.d.Store.UpdateSeat(ctx, st, s.evA(a, ObjectSeat, ActMark, seatID, OutcomeAllowed)); err != nil {
		_ = s.recordA(ctx, a, ObjectSeat, ActMark, seatID, OutcomeError)
		return Seat{}, storeErr(err)
	}
	s.kick(a.TenantID)
	return st, nil
}

// Customer is a signed-in customer, for the customer-facing methods
// (the portal and the phone's customer door, wired by core: no route of
// this module takes one).
type Customer struct {
	TenantID   string
	CustomerID string
}

func (cu Customer) valid() bool { return ids.IsUUID(cu.TenantID) && ids.IsUUID(cu.CustomerID) }

func (s *Service) evC(cu Customer, object, act, id, outcome string) audit.Event {
	return s.ev(cu.TenantID, "", customerSource, object, act, id, outcome)
}

// actsFor checks that the customer may act for the attendee: themself,
// or someone the guardian link names.
func (s *Service) actsFor(ctx context.Context, cu Customer, attendeeID string) bool {
	if attendeeID == cu.CustomerID {
		return true
	}
	return s.d.ActsFor != nil && ids.IsUUID(attendeeID) && s.d.ActsFor(ctx, cu.TenantID, cu.CustomerID, attendeeID) == nil
}

// Opening is a session a customer may book, with its class's title and
// place and the seats left (0: the waitlist).
type Opening struct {
	Session  Session `json:"session"`
	Title    string  `json:"title"`
	Location string  `json:"location"`
	Free     int     `json:"free"`
	Level    bool    `json:"level"` // the class has a level to meet
}

// Openings are the scheduled sessions of active classes from one day to
// another, both included, still to start: for a customer. No staff ids.
func (s *Service) Openings(ctx context.Context, cu Customer, from, to string) ([]Opening, error) {
	if !cu.valid() {
		return nil, ErrForbidden
	}
	f, t, ok := s.days(from, to)
	if !ok {
		return nil, ErrInvalid
	}
	list, err := s.d.Store.Sessions(ctx, cu.TenantID, f, t)
	if err != nil {
		return nil, ErrInternal
	}
	cls := map[string]Class{}
	out := []Opening{}
	now := s.now()
	for _, ss := range list {
		if ss.Status != SessionScheduled || !ss.StartsAt.After(now) {
			continue
		}
		c, ok := cls[ss.ClassID]
		if !ok {
			if c, err = s.d.Store.Class(ctx, cu.TenantID, ss.ClassID); err != nil {
				return nil, ErrInternal
			}
			cls[ss.ClassID] = c
		}
		if !c.Active {
			continue
		}
		free := c.Cap() - ss.Booked
		if free < 0 {
			free = 0
		}
		out = append(out, Opening{Session: ss, Title: c.Title, Location: c.Location, Free: free, Level: c.LevelRef != ""})
	}
	if err := s.record(ctx, s.evC(cu, ObjectSession, ActView, "", OutcomeAllowed)); err != nil {
		return nil, err
	}
	return out, nil
}

// OpeningsFor are the openings one attendee may take, for the customer
// booking: the customer themself or someone they act for (else
// ErrNotFound). A class with a level shows only when the attendee meets
// it (Eligible), so a guardian sees just the classes their child can
// book.
func (s *Service) OpeningsFor(ctx context.Context, cu Customer, attendeeID, from, to string) ([]Opening, error) {
	if !cu.valid() {
		return nil, ErrForbidden
	}
	if !s.actsFor(ctx, cu, attendeeID) {
		return nil, ErrNotFound
	}
	all, err := s.Openings(ctx, cu, from, to)
	if err != nil {
		return nil, err
	}
	levels := map[string]string{}
	out := []Opening{}
	for _, o := range all {
		if !o.Level {
			out = append(out, o)
			continue
		}
		ref, ok := levels[o.Session.ClassID]
		if !ok {
			c, err := s.d.Store.Class(ctx, cu.TenantID, o.Session.ClassID)
			if err != nil {
				return nil, ErrInternal
			}
			ref, levels[o.Session.ClassID] = c.LevelRef, c.LevelRef
		}
		if s.d.Eligible != nil && s.d.Eligible(ctx, cu.TenantID, attendeeID, ref) == nil {
			out = append(out, o)
		}
	}
	return out, nil
}

// customerSeat strips a seat to what a customer sees.
func customerSeat(st Seat) Seat {
	st.BookedBy, st.MarkedBy = "", ""
	return st
}

// BookFor takes a seat for the customer or for someone they act for (a
// guardian booking a child's seat).
func (s *Service) BookFor(ctx context.Context, cu Customer, sessionID, attendeeID string) (Seat, error) {
	if !cu.valid() {
		return Seat{}, ErrForbidden
	}
	if !s.actsFor(ctx, cu, attendeeID) {
		return Seat{}, s.refuseE(ctx, s.evC(cu, ObjectSeat, ActRefused, "", OutcomeDenied), ErrForbidden)
	}
	ss, err := s.loadSession(ctx, cu.TenantID, sessionID)
	if err != nil {
		return Seat{}, err
	}
	st := Seat{}
	if attendeeID != cu.CustomerID {
		st.GuardianRef = cu.CustomerID
	}
	got, err := s.book(ctx, cu.TenantID, ss, attendeeID, st, s.evC(cu, ObjectSeat, ActBook, "", OutcomeAllowed))
	if err != nil {
		return Seat{}, err
	}
	return customerSeat(got), nil
}

// CancelFor cancels a seat of the customer or of someone they act for,
// before the session starts.
func (s *Service) CancelFor(ctx context.Context, cu Customer, seatID string) (Cancelled, error) {
	if !cu.valid() {
		return Cancelled{}, ErrForbidden
	}
	st, err := s.loadSeat(ctx, cu.TenantID, seatID)
	if err != nil {
		return Cancelled{}, err
	}
	if !s.actsFor(ctx, cu, st.AttendeeRef) {
		return Cancelled{}, s.refuseE(ctx, s.evC(cu, ObjectSeat, ActRefused, seatID, OutcomeDenied), ErrNotFound)
	}
	ss, err := s.d.Store.Session(ctx, cu.TenantID, st.SessionID)
	if err != nil {
		return Cancelled{}, ErrInternal
	}
	if !ss.StartsAt.After(s.now()) {
		return Cancelled{}, ErrConflict
	}
	got, err := s.cancel(ctx, cu.TenantID, st, s.evC(cu, ObjectSeat, ActCancel, seatID, OutcomeAllowed))
	if err != nil {
		return Cancelled{}, err
	}
	got.Seat = customerSeat(got.Seat)
	for i := range got.Promoted {
		got.Promoted[i] = Seat{ID: got.Promoted[i].ID, Status: got.Promoted[i].Status}
	}
	return got, nil
}

// SeatsFor are the seats, from one day to another, of the attendees the
// customer names: themself and those they act for. Anyone else named is
// refused.
func (s *Service) SeatsFor(ctx context.Context, cu Customer, attendees []string, from, to string) ([]Seat, error) {
	if !cu.valid() {
		return nil, ErrForbidden
	}
	if len(attendees) == 0 || len(attendees) > 10 {
		return nil, ErrInvalid
	}
	for _, id := range attendees {
		if !s.actsFor(ctx, cu, id) {
			return nil, s.refuseE(ctx, s.evC(cu, ObjectSeat, ActRefused, "", OutcomeDenied), ErrForbidden)
		}
	}
	f, t, ok := s.days(from, to)
	if !ok {
		return nil, ErrInvalid
	}
	list, err := s.d.Store.AttendeeSeats(ctx, cu.TenantID, attendees, f, t)
	if err != nil {
		return nil, ErrInternal
	}
	for i := range list {
		list[i] = customerSeat(list[i])
	}
	if err := s.record(ctx, s.evC(cu, ObjectSeat, ActView, "", OutcomeAllowed)); err != nil {
		return nil, err
	}
	return list, nil
}
