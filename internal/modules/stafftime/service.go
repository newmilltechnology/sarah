package stafftime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/ids"
)

// Audit object types and actions. Events carry ids only.
const (
	ObjectPunch  = "stafftime.punch"
	ObjectSheet  = "stafftime.timesheet"
	ObjectPerson = "stafftime.person"
	ObjectExport = "stafftime.export"

	ActClockIn  = ".clock_in"
	ActClockOut = ".clock_out"
	ActAdd      = ".add"
	ActEdit     = ".edit"
	ActView     = ".view"
	ActSubmit   = ".submit"
	ActApprove  = ".approve"
	ActReopen   = ".reopen"
	ActChange   = ".change"
	ActCreate   = ".create"
	ActAgain    = ".download_again"
	ActRefused  = ".refused"

	OutcomeAllowed = "allowed"
	OutcomeDenied  = "denied"
	OutcomeError   = "error"

	auditSource = "stafftime"
)

// Schedule gives the minutes a staff member was scheduled on each day, by
// YYYY-MM-DD, from the scheduling module when the build has it. The
// adapter over scheduling's "scheduling.staff" service is wired in
// serverwire once that service is on main.
type Schedule interface {
	ScheduledMinutes(ctx context.Context, a authz.Actor, userID string, from, to time.Time, loc *time.Location) (map[string]int, error)
}

// Deps is what the service needs.
type Deps struct {
	Store  Store
	Writer *audit.Writer
	// Config reads a business's settings (LoadConfig over the core's
	// settings in the server).
	Config func(ctx context.Context, tenantID string) (Config, error)
	// Staff lists a business's users, for names and the period summary.
	Staff users.Lister
	// Schedule is nil when the build has no scheduling.
	Schedule Schedule
	Now      func() time.Time
	// Kick moves pending audit records into the chain; nil for none.
	Kick func(tenantID string)
}

// Service checks permission on and audits every staff time read and write.
// Policy lives here, never in the HTTP layer.
type Service struct{ d Deps }

// New returns a Service.
func New(d Deps) (*Service, error) {
	if d.Store == nil || d.Writer == nil || d.Config == nil || d.Staff == nil || d.Now == nil {
		return nil, errors.New("stafftime: incomplete deps")
	}
	return &Service{d: d}, nil
}

// NotReady is returned when a period cannot be approved or exported; it
// names the users whose timesheets hold it back, by id only.
type NotReady struct{ UserIDs []string }

func (e *NotReady) Error() string { return string(CodeNotReady) }
func (e *NotReady) Unwrap() error { return ErrNotReady }

// ClockRole reports whether r may clock in and keep a timesheet. A vendor
// is an outside party, not staff.
func ClockRole(r authz.Role) bool {
	switch r {
	case authz.RoleAdmin, authz.RoleClinician, authz.RoleFrontDesk, authz.RoleMaintenanceTech,
		authz.RoleInstructor, authz.RoleTechnician, authz.RoleAttendant, authz.RoleTrainer:
		return true
	}
	return false
}

func signedIn(a authz.Actor) bool {
	return ids.IsUUID(a.TenantID) && ids.IsUUID(a.UserID) && !a.Disabled
}

func staff(a authz.Actor) bool { return signedIn(a) && ClockRole(a.Role) }

func admin(a authz.Actor) bool { return signedIn(a) && a.Role == authz.RoleAdmin }

func stamp(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

func (s *Service) now() time.Time { return stamp(s.d.Now()) }

func (s *Service) event(a authz.Actor, object, act, objectID, outcome string) audit.Event {
	return audit.Event{TenantID: a.TenantID, ActorUserID: a.UserID, Action: object + act, ObjectType: object,
		ObjectID: objectID, Outcome: outcome, Source: auditSource, At: s.now()}
}

// record writes straight to the chain: views and refusals.
func (s *Service) record(ctx context.Context, a authz.Actor, object, act, objectID, outcome string) error {
	if !ids.IsUUID(a.TenantID) {
		return ErrInternal
	}
	ev := s.event(a, object, act, objectID, outcome)
	if !ids.IsUUID(a.UserID) {
		ev.ActorUserID = ""
	}
	if err := s.d.Writer.Record(ctx, ev); err != nil {
		return ErrInternal
	}
	return nil
}

func (s *Service) refuse(ctx context.Context, a authz.Actor, object, objectID string, cause error) error {
	if !ids.IsUUID(a.TenantID) {
		return cause
	}
	if err := s.record(ctx, a, object, ActRefused, objectID, OutcomeDenied); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

// write runs a store write that saves its event with it, then moves the
// event into the chain. A failed write is recorded as an error, best effort.
func (s *Service) write(ctx context.Context, a authz.Actor, object, act, objectID string, fn func(audit.Event) error) error {
	if err := fn(s.event(a, object, act, objectID, OutcomeAllowed)); err != nil {
		_ = s.record(ctx, a, object, act, objectID, OutcomeError)
		return err
	}
	if s.d.Kick != nil {
		s.d.Kick(a.TenantID)
	}
	return nil
}

func checkText(s string, max int, required bool) bool {
	if required && strings.TrimSpace(s) == "" {
		return false
	}
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= max
}

func (s *Service) config(ctx context.Context, tenantID string) (Config, error) {
	c, err := s.d.Config(ctx, tenantID)
	if err != nil {
		return Config{}, ErrInternal
	}
	return c, nil
}

// periodOf checks that start is the first day of a pay period.
func periodOf(c Config, start string) (Period, error) {
	d, ok := ParseDate(start)
	if !ok || !c.IsPeriodStart(d) {
		return Period{}, ErrInvalid
	}
	return c.PeriodFor(d), nil
}

func (s *Service) sheetRow(ctx context.Context, tenantID, userID string, p Period) (SheetRow, error) {
	r, ok, err := s.d.Store.Sheet(ctx, tenantID, userID, FormatDate(p.Start))
	if err != nil {
		return SheetRow{}, err
	}
	if !ok {
		r = SheetRow{TenantID: tenantID, UserID: userID, PeriodStart: FormatDate(p.Start), PeriodEnd: FormatDate(p.End), Status: StatusOpen}
	}
	return r, nil
}

// locked reports whether the period holding instant t is submitted or
// approved for userID.
func (s *Service) locked(ctx context.Context, c Config, tenantID, userID string, t time.Time) (bool, error) {
	r, err := s.sheetRow(ctx, tenantID, userID, c.PeriodFor(DayOf(t, c.Loc)))
	if err != nil {
		return false, err
	}
	return r.Status != StatusOpen, nil
}

// ClockIn opens a punch for the caller, stamped now.
func (s *Service) ClockIn(ctx context.Context, a authz.Actor, note string) (Punch, error) {
	if !staff(a) {
		return Punch{}, s.refuse(ctx, a, ObjectPunch, "", ErrForbidden)
	}
	if !checkText(note, MaxNote, false) {
		return Punch{}, ErrInvalid
	}
	c, err := s.config(ctx, a.TenantID)
	if err != nil {
		return Punch{}, err
	}
	now := s.now()
	if l, err := s.locked(ctx, c, a.TenantID, a.UserID, now); err != nil {
		return Punch{}, err
	} else if l {
		return Punch{}, ErrLocked
	}
	id, err := ids.NewUUID()
	if err != nil {
		return Punch{}, ErrInternal
	}
	p := Punch{ID: id, TenantID: a.TenantID, UserID: a.UserID, In: now, Source: SourceSelf, Note: note, CreatedBy: a.UserID, CreatedAt: now}
	err = s.write(ctx, a, ObjectPunch, ActClockIn, id, func(e audit.Event) error { return s.d.Store.InsertPunch(ctx, p, e) })
	return p, err
}

// ClockOut closes the caller's open punch, stamped now.
func (s *Service) ClockOut(ctx context.Context, a authz.Actor, note string) (Punch, error) {
	if !staff(a) {
		return Punch{}, s.refuse(ctx, a, ObjectPunch, "", ErrForbidden)
	}
	if !checkText(note, MaxNote, false) {
		return Punch{}, ErrInvalid
	}
	open, err := s.d.Store.OpenPunch(ctx, a.TenantID, a.UserID)
	if err != nil {
		return Punch{}, err
	}
	if open == nil {
		return Punch{}, ErrConflict
	}
	out := s.now()
	if !out.After(open.In) {
		return Punch{}, ErrConflict
	}
	if err := s.write(ctx, a, ObjectPunch, ActClockOut, open.ID, func(e audit.Event) error {
		return s.d.Store.ClosePunch(ctx, a.TenantID, open.ID, out, note, e)
	}); err != nil {
		return Punch{}, err
	}
	p := *open
	p.Out = &out
	if note != "" {
		p.Note = note
	}
	return p, nil
}

// Current is the caller's open punch, or nil.
func (s *Service) Current(ctx context.Context, a authz.Actor) (*Punch, error) {
	if !staff(a) {
		return nil, s.refuse(ctx, a, ObjectPunch, "", ErrForbidden)
	}
	return s.d.Store.OpenPunch(ctx, a.TenantID, a.UserID)
}

// Periods are the pay period holding around and the six before it.
func (s *Service) Periods(ctx context.Context, a authz.Actor, around time.Time) ([]Period, error) {
	if !staff(a) {
		return nil, s.refuse(ctx, a, ObjectSheet, "", ErrForbidden)
	}
	c, err := s.config(ctx, a.TenantID)
	if err != nil {
		return nil, err
	}
	return c.Periods(around, 6), nil
}

// build lays out userID's timesheet for p.
func (s *Service) build(ctx context.Context, a authz.Actor, c Config, userID string, p Period) (Timesheet, error) {
	row, err := s.sheetRow(ctx, a.TenantID, userID, p)
	if err != nil {
		return Timesheet{}, err
	}
	punches, err := s.d.Store.Punches(ctx, a.TenantID, userID, c.FetchFrom(p), c.FetchTo(p))
	if err != nil {
		return Timesheet{}, err
	}
	var sched map[string]int
	if s.d.Schedule != nil {
		if sched, err = s.d.Schedule.ScheduledMinutes(ctx, a, userID, StartOfDay(p.Start, c.Loc), c.FetchTo(p), c.Loc); err != nil {
			return Timesheet{}, err
		}
	}
	return c.Build(p, row, punches, sched), nil
}

// Timesheet is userID's timesheet for the period starting periodStart.
// userID "" is the caller. Only an administrator sees another's.
func (s *Service) Timesheet(ctx context.Context, a authz.Actor, userID, periodStart string) (Timesheet, error) {
	if userID == "" {
		userID = a.UserID
	}
	if !staff(a) || (userID != a.UserID && !admin(a)) {
		return Timesheet{}, s.refuse(ctx, a, ObjectSheet, "", ErrForbidden)
	}
	if !ids.IsUUID(userID) {
		return Timesheet{}, ErrInvalid
	}
	c, err := s.config(ctx, a.TenantID)
	if err != nil {
		return Timesheet{}, err
	}
	p, err := periodOf(c, periodStart)
	if err != nil {
		return Timesheet{}, err
	}
	ts, err := s.build(ctx, a, c, userID, p)
	if err != nil {
		_ = s.record(ctx, a, ObjectSheet, ActView, userID, OutcomeError)
		return Timesheet{}, err
	}
	if err := s.record(ctx, a, ObjectSheet, ActView, userID, OutcomeAllowed); err != nil {
		return Timesheet{}, err
	}
	return ts, nil
}

// Submit hands the caller's timesheet for the period to an administrator.
// It is refused while a punch in the period is open.
func (s *Service) Submit(ctx context.Context, a authz.Actor, periodStart string) (Timesheet, error) {
	if !staff(a) {
		return Timesheet{}, s.refuse(ctx, a, ObjectSheet, "", ErrForbidden)
	}
	c, err := s.config(ctx, a.TenantID)
	if err != nil {
		return Timesheet{}, err
	}
	p, err := periodOf(c, periodStart)
	if err != nil {
		return Timesheet{}, err
	}
	ts, err := s.build(ctx, a, c, a.UserID, p)
	if err != nil {
		return Timesheet{}, err
	}
	if ts.Status != StatusOpen {
		return Timesheet{}, ErrLocked
	}
	if hasFlag(ts, FlagOpenPunch) {
		return Timesheet{}, &NotReady{UserIDs: []string{a.UserID}}
	}
	now := s.now()
	row := SheetRow{TenantID: a.TenantID, UserID: a.UserID, PeriodStart: ts.PeriodStart, PeriodEnd: ts.PeriodEnd,
		Status: StatusSubmitted, SubmittedAt: &now}
	if err := s.write(ctx, a, ObjectSheet, ActSubmit, a.UserID, func(e audit.Event) error { return s.d.Store.PutSheet(ctx, row, e) }); err != nil {
		return Timesheet{}, err
	}
	ts.Status, ts.SubmittedAt = StatusSubmitted, &now
	return ts, nil
}

func hasFlag(ts Timesheet, f string) bool {
	for _, x := range ts.Flags {
		if x == f {
			return true
		}
	}
	return false
}

// Approve approves userID's submitted timesheet. Administrator only.
func (s *Service) Approve(ctx context.Context, a authz.Actor, userID, periodStart string) (Timesheet, error) {
	if !admin(a) {
		return Timesheet{}, s.refuse(ctx, a, ObjectSheet, "", ErrForbidden)
	}
	if !ids.IsUUID(userID) {
		return Timesheet{}, ErrInvalid
	}
	c, err := s.config(ctx, a.TenantID)
	if err != nil {
		return Timesheet{}, err
	}
	p, err := periodOf(c, periodStart)
	if err != nil {
		return Timesheet{}, err
	}
	ts, err := s.build(ctx, a, c, userID, p)
	if err != nil {
		return Timesheet{}, err
	}
	if ts.Status != StatusSubmitted || hasFlag(ts, FlagOpenPunch) {
		return Timesheet{}, &NotReady{UserIDs: []string{userID}}
	}
	now := s.now()
	row := SheetRow{TenantID: a.TenantID, UserID: userID, PeriodStart: ts.PeriodStart, PeriodEnd: ts.PeriodEnd,
		Status: StatusApproved, SubmittedAt: ts.SubmittedAt, ApprovedBy: a.UserID, ApprovedAt: &now}
	if err := s.write(ctx, a, ObjectSheet, ActApprove, userID, func(e audit.Event) error { return s.d.Store.PutSheet(ctx, row, e) }); err != nil {
		return Timesheet{}, err
	}
	ts.Status, ts.ApprovedBy, ts.ApprovedAt = StatusApproved, a.UserID, &now
	return ts, nil
}

// Reopen puts a submitted or approved timesheet back to open, with a
// reason. Administrator only.
func (s *Service) Reopen(ctx context.Context, a authz.Actor, userID, periodStart, reason string) (Timesheet, error) {
	if !admin(a) {
		return Timesheet{}, s.refuse(ctx, a, ObjectSheet, "", ErrForbidden)
	}
	if !ids.IsUUID(userID) || !checkText(reason, MaxReason, true) {
		return Timesheet{}, ErrInvalid
	}
	c, err := s.config(ctx, a.TenantID)
	if err != nil {
		return Timesheet{}, err
	}
	p, err := periodOf(c, periodStart)
	if err != nil {
		return Timesheet{}, err
	}
	row, err := s.sheetRow(ctx, a.TenantID, userID, p)
	if err != nil {
		return Timesheet{}, err
	}
	if row.Status == StatusOpen {
		return Timesheet{}, ErrConflict
	}
	row = SheetRow{TenantID: a.TenantID, UserID: userID, PeriodStart: row.PeriodStart, PeriodEnd: row.PeriodEnd,
		Status: StatusOpen, ReopenReason: reason}
	if err := s.write(ctx, a, ObjectSheet, ActReopen, userID, func(e audit.Event) error { return s.d.Store.PutSheet(ctx, row, e) }); err != nil {
		return Timesheet{}, err
	}
	return s.build(ctx, a, c, userID, p)
}

// checkSpan validates an administrator's punch times for userID: in before
// out, out not in the future, no longer than MaxPunch, neither end in a
// locked period, and no overlap with the user's other punches (skip is the
// punch being edited).
func (s *Service) checkSpan(ctx context.Context, c Config, tenantID, userID, skip string, in, out time.Time) error {
	if in.IsZero() || !out.After(in) || out.Sub(in) > MaxPunch || out.After(s.now()) {
		return ErrInvalid
	}
	for _, t := range []time.Time{in, out} {
		if l, err := s.locked(ctx, c, tenantID, userID, t); err != nil {
			return err
		} else if l {
			return ErrLocked
		}
	}
	near, err := s.d.Store.Punches(ctx, tenantID, userID, in.Add(-MaxPunch), out)
	if err != nil {
		return err
	}
	for _, q := range near {
		if q.ID == skip {
			continue
		}
		qOut := s.now()
		if q.Out != nil {
			qOut = *q.Out
		}
		if q.In.Before(out) && in.Before(qOut) {
			return ErrConflict
		}
	}
	return nil
}

// AddPunch enters a closed punch for userID, with a reason. Administrator
// only.
func (s *Service) AddPunch(ctx context.Context, a authz.Actor, userID string, in, out time.Time, reason string) (Punch, error) {
	if !admin(a) {
		return Punch{}, s.refuse(ctx, a, ObjectPunch, "", ErrForbidden)
	}
	if !ids.IsUUID(userID) || !checkText(reason, MaxReason, true) {
		return Punch{}, ErrInvalid
	}
	in, out = stamp(in), stamp(out)
	c, err := s.config(ctx, a.TenantID)
	if err != nil {
		return Punch{}, err
	}
	if err := s.checkSpan(ctx, c, a.TenantID, userID, "", in, out); err != nil {
		return Punch{}, err
	}
	id, err := ids.NewUUID()
	if err != nil {
		return Punch{}, ErrInternal
	}
	p := Punch{ID: id, TenantID: a.TenantID, UserID: userID, In: in, Out: &out, Source: SourceAdmin, Note: reason,
		CreatedBy: a.UserID, CreatedAt: s.now()}
	err = s.write(ctx, a, ObjectPunch, ActAdd, id, func(e audit.Event) error { return s.d.Store.InsertPunch(ctx, p, e) })
	return p, err
}

// EditPunch changes a punch's times, with a reason; the old times are
// kept. It also closes a forgotten open punch. Administrator only.
func (s *Service) EditPunch(ctx context.Context, a authz.Actor, punchID string, in, out time.Time, reason string) (Punch, error) {
	if !admin(a) {
		return Punch{}, s.refuse(ctx, a, ObjectPunch, punchID, ErrForbidden)
	}
	if !ids.IsUUID(punchID) || !checkText(reason, MaxReason, true) {
		return Punch{}, ErrInvalid
	}
	in, out = stamp(in), stamp(out)
	p, err := s.d.Store.GetPunch(ctx, a.TenantID, punchID)
	if err != nil {
		return Punch{}, err
	}
	c, err := s.config(ctx, a.TenantID)
	if err != nil {
		return Punch{}, err
	}
	if l, err := s.locked(ctx, c, a.TenantID, p.UserID, p.In); err != nil {
		return Punch{}, err
	} else if l {
		return Punch{}, ErrLocked
	}
	if err := s.checkSpan(ctx, c, a.TenantID, p.UserID, p.ID, in, out); err != nil {
		return Punch{}, err
	}
	eid, err := ids.NewUUID()
	if err != nil {
		return Punch{}, ErrInternal
	}
	ed := Edit{ID: eid, TenantID: a.TenantID, PunchID: p.ID, By: a.UserID, At: s.now(), Reason: reason,
		OldIn: p.In, OldOut: p.Out, NewIn: in, NewOut: out}
	if err := s.write(ctx, a, ObjectPunch, ActEdit, p.ID, func(e audit.Event) error { return s.d.Store.EditPunch(ctx, ed, e) }); err != nil {
		return Punch{}, err
	}
	p.In, p.Out, p.Edited = in, &out, true
	return p, nil
}

// SetPerson sets the employee id the payroll system knows userID by; ""
// clears it. Administrator only.
func (s *Service) SetPerson(ctx context.Context, a authz.Actor, userID, payrollRef string) error {
	if !admin(a) {
		return s.refuse(ctx, a, ObjectPerson, "", ErrForbidden)
	}
	if !ids.IsUUID(userID) || (payrollRef != "" && !refRE.MatchString(payrollRef)) {
		return ErrInvalid
	}
	return s.write(ctx, a, ObjectPerson, ActChange, userID, func(e audit.Event) error {
		return s.d.Store.PutPerson(ctx, a.TenantID, userID, payrollRef, e)
	})
}

var refRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// SummaryRow is one person's line in the period summary.
type SummaryRow struct {
	UserID     string   `json:"user_id"`
	Name       string   `json:"name"`
	PayrollRef string   `json:"payroll_ref"`
	Status     Status   `json:"status"`
	Regular    int      `json:"regular_minutes"`
	Overtime   int      `json:"overtime_minutes"`
	Flags      []string `json:"flags"`
	HasTime    bool     `json:"has_time"`
	sheet      Timesheet
}

// summary builds every timesheet of the period: each active staff user's,
// and anyone else's with a punch in it.
func (s *Service) summary(ctx context.Context, a authz.Actor, c Config, p Period) ([]SummaryRow, error) {
	list, err := s.d.Staff.ListByTenant(ctx, a.TenantID)
	if err != nil {
		return nil, err
	}
	refs, err := s.d.Store.People(ctx, a.TenantID)
	if err != nil {
		return nil, err
	}
	rows, err := s.d.Store.Sheets(ctx, a.TenantID, FormatDate(p.Start))
	if err != nil {
		return nil, err
	}
	all, err := s.d.Store.Punches(ctx, a.TenantID, "", c.FetchFrom(p), c.FetchTo(p))
	if err != nil {
		return nil, err
	}
	byUser := map[string][]Punch{}
	for _, pu := range all {
		byUser[pu.UserID] = append(byUser[pu.UserID], pu)
	}
	byRow := map[string]SheetRow{}
	for _, r := range rows {
		byRow[r.UserID] = r
	}
	names := map[string]string{}
	include := map[string]bool{}
	for _, u := range list {
		names[u.ID] = u.DisplayName
		if u.DisabledAt == nil && ClockRole(u.Role) {
			include[u.ID] = true
		}
	}
	first, last := StartOfDay(p.Start, c.Loc), c.FetchTo(p)
	for uid, ps := range byUser {
		for _, pu := range ps {
			if !pu.In.Before(first) && pu.In.Before(last) {
				include[uid] = true
			}
		}
	}
	out := []SummaryRow{}
	for uid := range include {
		row, ok := byRow[uid]
		if !ok {
			row = SheetRow{UserID: uid, Status: StatusOpen}
		}
		ts := c.Build(p, row, byUser[uid], nil)
		hasTime := false
		for _, d := range ts.Days {
			if len(d.Punches) > 0 {
				hasTime = true
			}
		}
		out = append(out, SummaryRow{UserID: uid, Name: names[uid], PayrollRef: refs[uid], Status: ts.Status,
			Regular: ts.Regular, Overtime: ts.Overtime, Flags: ts.Flags, HasTime: hasTime, sheet: ts})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].UserID < out[j].UserID
	})
	return out, nil
}

// Summary lists every timesheet of the period. Administrator only.
func (s *Service) Summary(ctx context.Context, a authz.Actor, periodStart string) ([]SummaryRow, error) {
	if !admin(a) {
		return nil, s.refuse(ctx, a, ObjectSheet, "", ErrForbidden)
	}
	c, err := s.config(ctx, a.TenantID)
	if err != nil {
		return nil, err
	}
	p, err := periodOf(c, periodStart)
	if err != nil {
		return nil, err
	}
	out, err := s.summary(ctx, a, c, p)
	if err != nil {
		_ = s.record(ctx, a, ObjectSheet, ActView, "", OutcomeError)
		return nil, err
	}
	if err := s.record(ctx, a, ObjectSheet, ActView, "", OutcomeAllowed); err != nil {
		return nil, err
	}
	return out, nil
}

// exportFile builds the CSV for p, refusing when anyone with time in the
// period is not approved or has no payroll ref.
func (s *Service) exportFile(ctx context.Context, a authz.Actor, c Config, p Period) ([]byte, int, error) {
	rows, err := s.summary(ctx, a, c, p)
	if err != nil {
		return nil, 0, err
	}
	var held []string
	var people []CSVPerson
	for _, r := range rows {
		if !r.HasTime {
			continue
		}
		if r.Status != StatusApproved || r.PayrollRef == "" {
			held = append(held, r.UserID)
			continue
		}
		people = append(people, CSVPerson{PayrollRef: r.PayrollRef, Name: r.Name, Sheet: r.sheet})
	}
	if len(held) > 0 {
		return nil, 0, &NotReady{UserIDs: held}
	}
	b, n, err := WriteCSV(people)
	if err != nil {
		return nil, 0, ErrInternal
	}
	return b, n, nil
}

func (s *Service) saveExport(ctx context.Context, a authz.Actor, p Period, b []byte, n int, again string) (Export, error) {
	id, err := ids.NewUUID()
	if err != nil {
		return Export{}, ErrInternal
	}
	sum := sha256.Sum256(b)
	x := Export{ID: id, TenantID: a.TenantID, PeriodStart: FormatDate(p.Start), PeriodEnd: FormatDate(p.End),
		CreatedBy: a.UserID, CreatedAt: s.now(), Rows: n, SHA256: hex.EncodeToString(sum[:]), ReexportOf: again}
	act := ActCreate
	if again != "" {
		act = ActAgain
	}
	err = s.write(ctx, a, ObjectExport, act, id, func(e audit.Event) error { return s.d.Store.InsertExport(ctx, x, e) })
	return x, err
}

// Export builds the payroll file for the period from approved timesheets
// and records it. Administrator only.
func (s *Service) Export(ctx context.Context, a authz.Actor, periodStart string) (Export, []byte, error) {
	if !admin(a) {
		return Export{}, nil, s.refuse(ctx, a, ObjectExport, "", ErrForbidden)
	}
	c, err := s.config(ctx, a.TenantID)
	if err != nil {
		return Export{}, nil, err
	}
	p, err := periodOf(c, periodStart)
	if err != nil {
		return Export{}, nil, err
	}
	b, n, err := s.exportFile(ctx, a, c, p)
	if err != nil {
		return Export{}, nil, err
	}
	x, err := s.saveExport(ctx, a, p, b, n, "")
	if err != nil {
		return Export{}, nil, err
	}
	return x, b, nil
}

// ExportAgain rebuilds an earlier export's file and records the download
// as a new export that names the first. Administrator only.
func (s *Service) ExportAgain(ctx context.Context, a authz.Actor, exportID string) (Export, []byte, error) {
	if !admin(a) {
		return Export{}, nil, s.refuse(ctx, a, ObjectExport, exportID, ErrForbidden)
	}
	if !ids.IsUUID(exportID) {
		return Export{}, nil, ErrNotFound
	}
	prev, err := s.d.Store.GetExport(ctx, a.TenantID, exportID)
	if err != nil {
		return Export{}, nil, err
	}
	c, err := s.config(ctx, a.TenantID)
	if err != nil {
		return Export{}, nil, err
	}
	p, err := periodOf(c, prev.PeriodStart)
	if err != nil {
		return Export{}, nil, ErrNotReady // the pay period setting changed since
	}
	b, n, err := s.exportFile(ctx, a, c, p)
	if err != nil {
		return Export{}, nil, err
	}
	first := prev.ID
	if prev.ReexportOf != "" {
		first = prev.ReexportOf
	}
	x, err := s.saveExport(ctx, a, p, b, n, first)
	if err != nil {
		return Export{}, nil, err
	}
	return x, b, nil
}
