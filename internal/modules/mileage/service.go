package mileage

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/ids"
)

// Audit object types and actions. Events carry ids only.
const (
	ObjectTrip   = "mileage.trip"
	ObjectPeriod = "mileage.period"

	ActCreate  = ".create"
	ActUpdate  = ".update"
	ActVoid    = ".void"
	ActView    = ".view"
	ActSummary = ".summary"
	ActPaid    = ".paid"
	ActExport  = ".export"
	ActRefused = ".refused"

	OutcomeAllowed = "allowed"
	OutcomeDenied  = "denied"
	OutcomeError   = "error"

	auditSource = "mileage"
)

// Deps is what the service needs.
type Deps struct {
	Store    Store
	Writer   *audit.Writer
	FieldKey []byte // 32 bytes
	// Driver reports whether a staff role logs trips. An administrator is
	// always a driver too.
	Driver func(authz.Role) bool
	// Office reports whether a staff role besides the administrator does
	// the office's mileage work; nil for none. The construction build
	// gives it to the front desk (Nicky, 2026-11-30).
	Office func(authz.Role) bool
	// Config reads a business's settings (LoadConfig in the server).
	Config func(ctx context.Context, tenantID string) (Config, error)
	// Staff lists a business's users, for names in the summary and file.
	Staff users.Lister
	// RefOK checks a trip's reference to another module's record for the
	// actor; nil means a build where trips take no reference.
	RefOK func(ctx context.Context, a authz.Actor, refType, refID string) error
	Now   func() time.Time
	Kick  func(tenantID string)
}

// Service checks permission on and audits every read and write.
type Service struct{ d Deps }

// New returns a Service.
func New(d Deps) (*Service, error) {
	if d.Store == nil || d.Writer == nil || len(d.FieldKey) != 32 || d.Driver == nil || d.Config == nil || d.Staff == nil || d.Now == nil {
		return nil, errors.New("mileage: incomplete deps")
	}
	return &Service{d: d}, nil
}

// DefaultDriver is every staff role but an outside vendor.
func DefaultDriver(r authz.Role) bool {
	switch r {
	case authz.RoleAdmin, authz.RoleFrontDesk, authz.RoleClinician, authz.RoleMaintenanceTech,
		authz.RoleInstructor, authz.RoleTechnician, authz.RoleAttendant, authz.RoleTrainer:
		return true
	}
	return false
}

func signedIn(a authz.Actor) bool {
	return ids.IsUUID(a.TenantID) && ids.IsUUID(a.UserID) && !a.Disabled
}

// office is whether a does the office's mileage work: every person's
// trips and totals, marking them paid and the mileage file.
func (s *Service) office(a authz.Actor) bool {
	return signedIn(a) && (a.Role == authz.RoleAdmin || (s.d.Office != nil && s.d.Office(a.Role)))
}

func (s *Service) driver(a authz.Actor) bool {
	return s.office(a) || (signedIn(a) && s.d.Driver(a.Role))
}

func (s *Service) now() time.Time { return s.d.Now().UTC().Truncate(time.Microsecond) }

func (s *Service) event(a authz.Actor, object, act, objectID, outcome string) audit.Event {
	return audit.Event{TenantID: a.TenantID, ActorUserID: a.UserID, Action: object + act, ObjectType: object,
		ObjectID: objectID, Outcome: outcome, Source: auditSource, At: s.now()}
}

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

func (s *Service) write(ctx context.Context, a authz.Actor, object, act, objectID string, fn func(audit.Event) error) error {
	if err := fn(s.event(a, object, act, objectID, OutcomeAllowed)); err != nil {
		_ = s.record(ctx, a, object, act, objectID, OutcomeError)
		if errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) {
			return err
		}
		return ErrInternal
	}
	if s.d.Kick != nil {
		s.d.Kick(a.TenantID)
	}
	return nil
}

func (s *Service) config(ctx context.Context, tenantID string) (Config, error) {
	c, err := s.d.Config(ctx, tenantID)
	if err != nil || c.Loc == nil {
		return Config{}, ErrInternal
	}
	return c, nil
}

type places struct {
	From string `json:"from"`
	To   string `json:"to"`
}

func aad(tenantID, id string) []byte { return []byte("mileage.trip:" + tenantID + ":" + id) }

func (s *Service) seal(tenantID, id string, p places) ([]byte, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return nil, ErrInternal
	}
	out, err := fieldcrypt.Seal(s.d.FieldKey, b, aad(tenantID, id))
	if err != nil {
		return nil, ErrInternal
	}
	return out, nil
}

func (s *Service) tripOf(r TripRow) (Trip, error) {
	t := Trip{ID: r.ID, TenantID: r.TenantID, UserID: r.UserID, Date: r.Date, Tenths: r.Tenths, Purpose: r.Purpose,
		RefType: r.RefType, RefID: r.RefID, Status: r.Status, Version: r.Version, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt, PaidBy: r.PaidBy, PaidAt: r.PaidAt, PaidTenths: r.PaidTenths, PaidRate: r.PaidRate}
	b, err := fieldcrypt.Open(s.d.FieldKey, r.Sealed, aad(r.TenantID, r.ID))
	if err != nil {
		return Trip{}, ErrInternal
	}
	var p places
	if err := json.Unmarshal(b, &p); err != nil {
		return Trip{}, ErrInternal
	}
	t.From, t.To = p.From, p.To
	return t, nil
}

// TripInput is a trip's editable fields.
type TripInput struct {
	Date    string `json:"date"`
	Tenths  int    `json:"tenths"`
	From    string `json:"from"`
	To      string `json:"to"`
	Purpose string `json:"purpose"`
	RefType string `json:"ref_type"`
	RefID   string `json:"ref_id"`
}

func textOK(v string, max int) bool { return utf8.ValidString(v) && utf8.RuneCountInString(v) <= max }

func oneOf(v string, list []string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// check validates a trip: a date no later than today in the business's
// zone, a distance, a purpose, and a reference the actor may read.
func (s *Service) check(ctx context.Context, a authz.Actor, c Config, in *TripInput) error {
	in.From, in.To = strings.TrimSpace(in.From), strings.TrimSpace(in.To)
	if _, ok := parseDate(in.Date); !ok || in.Date > s.d.Now().In(c.Loc).Format(dateLayout) {
		return ErrInvalid
	}
	if in.Tenths < 1 || in.Tenths > MaxTenths || !oneOf(in.Purpose, Purposes) || !textOK(in.From, MaxPlace) || !textOK(in.To, MaxPlace) {
		return ErrInvalid
	}
	if (in.RefType == "") != (in.RefID == "") {
		return ErrInvalid
	}
	if in.RefType != "" {
		if s.d.RefOK == nil || !ids.IsUUID(in.RefID) || len(in.RefType) > 64 || s.d.RefOK(ctx, a, in.RefType, in.RefID) != nil {
			return ErrInvalid
		}
	}
	return nil
}

// AddTrip logs a trip the caller drove.
func (s *Service) AddTrip(ctx context.Context, a authz.Actor, in TripInput) (Trip, error) {
	if !s.driver(a) {
		return Trip{}, s.refuse(ctx, a, ObjectTrip, "", ErrForbidden)
	}
	c, err := s.config(ctx, a.TenantID)
	if err != nil {
		return Trip{}, err
	}
	if err := s.check(ctx, a, c, &in); err != nil {
		return Trip{}, err
	}
	id, err := ids.NewUUID()
	if err != nil {
		return Trip{}, ErrInternal
	}
	sealed, err := s.seal(a.TenantID, id, places{in.From, in.To})
	if err != nil {
		return Trip{}, err
	}
	now := s.now()
	r := TripRow{ID: id, TenantID: a.TenantID, UserID: a.UserID, Date: in.Date, Tenths: in.Tenths, Sealed: sealed, Purpose: in.Purpose,
		RefType: in.RefType, RefID: in.RefID, Status: StatusSubmitted, Version: 1, CreatedBy: a.UserID, CreatedAt: now, UpdatedAt: now}
	if err := s.write(ctx, a, ObjectTrip, ActCreate, id, func(e audit.Event) error { return s.d.Store.InsertTrip(ctx, r, e) }); err != nil {
		return Trip{}, err
	}
	return s.tripOf(r)
}

// mine loads a trip the caller may change: their own, or any for the
// office. Another person's trip is not found.
func (s *Service) mine(ctx context.Context, a authz.Actor, id string) (TripRow, error) {
	if !s.driver(a) {
		return TripRow{}, s.refuse(ctx, a, ObjectTrip, "", ErrForbidden)
	}
	if !ids.IsUUID(id) {
		return TripRow{}, ErrNotFound
	}
	r, err := s.d.Store.GetTrip(ctx, a.TenantID, id)
	if err == ErrNotFound {
		return TripRow{}, ErrNotFound
	}
	if err != nil {
		return TripRow{}, ErrInternal
	}
	if r.UserID != a.UserID && !s.office(a) {
		return TripRow{}, s.refuse(ctx, a, ObjectTrip, id, ErrNotFound)
	}
	if r.Status != StatusSubmitted {
		return TripRow{}, ErrConflict
	}
	return r, nil
}

// UpdateTrip changes a submitted trip: its driver's own, or any for the
// office. version is the version last read.
func (s *Service) UpdateTrip(ctx context.Context, a authz.Actor, id string, version int, in TripInput) (Trip, error) {
	r, err := s.mine(ctx, a, id)
	if err != nil {
		return Trip{}, err
	}
	if version != r.Version {
		return Trip{}, ErrConflict
	}
	c, err := s.config(ctx, a.TenantID)
	if err != nil {
		return Trip{}, err
	}
	if err := s.check(ctx, a, c, &in); err != nil {
		return Trip{}, err
	}
	sealed, err := s.seal(a.TenantID, id, places{in.From, in.To})
	if err != nil {
		return Trip{}, err
	}
	r.Date, r.Tenths, r.Sealed, r.Purpose, r.RefType, r.RefID = in.Date, in.Tenths, sealed, in.Purpose, in.RefType, in.RefID
	r.Version, r.UpdatedAt = r.Version+1, s.now()
	if err := s.write(ctx, a, ObjectTrip, ActUpdate, id, func(e audit.Event) error { return s.d.Store.UpdateTrip(ctx, r, e) }); err != nil {
		return Trip{}, err
	}
	return s.tripOf(r)
}

// VoidTrip withdraws a submitted trip entered by mistake. It is kept.
func (s *Service) VoidTrip(ctx context.Context, a authz.Actor, id string, version int) (Trip, error) {
	r, err := s.mine(ctx, a, id)
	if err != nil {
		return Trip{}, err
	}
	if version != r.Version {
		return Trip{}, ErrConflict
	}
	r.Status, r.Version, r.UpdatedAt = StatusVoided, r.Version+1, s.now()
	if err := s.write(ctx, a, ObjectTrip, ActVoid, id, func(e audit.Event) error { return s.d.Store.UpdateTrip(ctx, r, e) }); err != nil {
		return Trip{}, err
	}
	return s.tripOf(r)
}

// Claims splits each trip's distance into the commute and the claim. For
// each person and day, the trips are taken in the order they were logged,
// and the first commute units of that day's driving are not paid. Voided
// trips count for nothing; a paid trip keeps the claim it was paid on.
func Claims(trips []TripRow, commuteUnits, rate int) map[string]Claim {
	sorted := append([]TripRow(nil), trips...)
	sortTrips(sorted)
	left := map[string]int{}
	out := map[string]Claim{}
	for _, t := range sorted {
		if t.Status == StatusVoided {
			out[t.ID] = Claim{TripID: t.ID}
			continue
		}
		k := t.UserID + "/" + t.Date
		l, seen := left[k]
		if !seen {
			l = commuteUnits * 10
		}
		var c Claim
		if t.Status == StatusPaid {
			c = Claim{TripID: t.ID, Commute: t.Tenths - t.PaidTenths, Claim: t.PaidTenths, Amount: Amount(t.PaidTenths, t.PaidRate)}
		} else {
			d := min(l, t.Tenths)
			c = Claim{TripID: t.ID, Commute: d, Claim: t.Tenths - d, Amount: Amount(t.Tenths-d, rate)}
		}
		left[k] = max(l-c.Commute, 0)
		out[t.ID] = c
	}
	return out
}

func (s *Service) period(c Config, start string) (Period, error) {
	if start == "" {
		return c.PeriodFor(mustDate(s.d.Now().In(c.Loc).Format(dateLayout))), nil
	}
	p, ok := c.periodOf(start)
	if !ok {
		return Period{}, ErrInvalid
	}
	return p, nil
}

func mustDate(v string) time.Time {
	t, _ := parseDate(v)
	return t
}

func (s *Service) view(c Config, p Period, rows []TripRow) (PeriodView, error) {
	claims := Claims(rows, c.Commute, c.Rate)
	v := PeriodView{Period: p, Unit: c.Unit, Rate: c.Rate, Trips: []Trip{}, Claims: []Claim{}}
	for _, r := range rows {
		t, err := s.tripOf(r)
		if err != nil {
			return PeriodView{}, err
		}
		v.Trips = append(v.Trips, t)
		v.Claims = append(v.Claims, claims[r.ID])
	}
	return v, nil
}

// MyPeriod is the caller's trips in the pay period starting periodStart,
// or the current one when it is "".
func (s *Service) MyPeriod(ctx context.Context, a authz.Actor, periodStart string) (PeriodView, error) {
	if !s.driver(a) {
		return PeriodView{}, s.refuse(ctx, a, ObjectPeriod, "", ErrForbidden)
	}
	c, err := s.config(ctx, a.TenantID)
	if err != nil {
		return PeriodView{}, err
	}
	p, err := s.period(c, periodStart)
	if err != nil {
		return PeriodView{}, err
	}
	rows, err := s.d.Store.Trips(ctx, a.TenantID, a.UserID, p.Start, p.End)
	if err != nil {
		return PeriodView{}, ErrInternal
	}
	if err := s.record(ctx, a, ObjectPeriod, ActView, a.UserID, OutcomeAllowed); err != nil {
		return PeriodView{}, err
	}
	return s.view(c, p, rows)
}

// summary builds every person's totals for a period.
func (s *Service) summary(ctx context.Context, a authz.Actor, c Config, p Period) ([]PersonSummary, []TripRow, error) {
	rows, err := s.d.Store.Trips(ctx, a.TenantID, "", p.Start, p.End)
	if err != nil {
		return nil, nil, ErrInternal
	}
	staff, err := s.d.Staff.ListByTenant(ctx, a.TenantID)
	if err != nil {
		return nil, nil, ErrInternal
	}
	names := map[string]string{}
	for _, u := range staff {
		names[u.ID] = u.DisplayName
	}
	claims := Claims(rows, c.Commute, c.Rate)
	by := map[string]*PersonSummary{}
	for _, r := range rows {
		if r.Status == StatusVoided {
			continue
		}
		ps, ok := by[r.UserID]
		if !ok {
			ps = &PersonSummary{UserID: r.UserID, Name: names[r.UserID], Paid: true, Claims: []Claim{}}
			by[r.UserID] = ps
		}
		cl := claims[r.ID]
		ps.Trips++
		ps.Driven += r.Tenths
		ps.Commute += cl.Commute
		ps.Claim += cl.Claim
		ps.Amount += cl.Amount
		ps.Paid = ps.Paid && r.Status == StatusPaid
		ps.Claims = append(ps.Claims, cl)
	}
	out := make([]PersonSummary, 0, len(by))
	for _, ps := range by {
		out = append(out, *ps)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].UserID < out[j].UserID
	})
	return out, rows, nil
}

// Summary is each person's trips and claim in a pay period. Office only.
func (s *Service) Summary(ctx context.Context, a authz.Actor, periodStart string) (Period, []PersonSummary, error) {
	if !s.office(a) {
		return Period{}, nil, s.refuse(ctx, a, ObjectPeriod, "", ErrForbidden)
	}
	c, err := s.config(ctx, a.TenantID)
	if err != nil {
		return Period{}, nil, err
	}
	p, err := s.period(c, periodStart)
	if err != nil {
		return Period{}, nil, err
	}
	out, _, err := s.summary(ctx, a, c, p)
	if err != nil {
		return Period{}, nil, err
	}
	if err := s.record(ctx, a, ObjectPeriod, ActSummary, "", OutcomeAllowed); err != nil {
		return Period{}, nil, err
	}
	return p, out, nil
}

// MarkPaid marks one person's submitted trips in a period paid, freezing
// each claim at today's rate. Office only.
func (s *Service) MarkPaid(ctx context.Context, a authz.Actor, userID, periodStart string) (int, error) {
	if !s.office(a) {
		return 0, s.refuse(ctx, a, ObjectPeriod, "", ErrForbidden)
	}
	if !ids.IsUUID(userID) || periodStart == "" {
		return 0, ErrInvalid
	}
	c, err := s.config(ctx, a.TenantID)
	if err != nil {
		return 0, err
	}
	p, err := s.period(c, periodStart)
	if err != nil {
		return 0, err
	}
	rows, err := s.d.Store.Trips(ctx, a.TenantID, userID, p.Start, p.End)
	if err != nil {
		return 0, ErrInternal
	}
	claims := Claims(rows, c.Commute, c.Rate)
	paid := []Paid{}
	for _, r := range rows {
		if r.Status == StatusSubmitted {
			paid = append(paid, Paid{TripID: r.ID, Tenths: claims[r.ID].Claim, Rate: c.Rate})
		}
	}
	if len(paid) == 0 {
		return 0, nil
	}
	at := s.now()
	if err := s.write(ctx, a, ObjectPeriod, ActPaid, userID, func(e audit.Event) error {
		return s.d.Store.MarkPaid(ctx, a.TenantID, paid, a.UserID, at, e)
	}); err != nil {
		return 0, err
	}
	return len(paid), nil
}

// Export is the period's trips as a file (CSV) for whoever pays them.
// Office only.
func (s *Service) Export(ctx context.Context, a authz.Actor, periodStart string) ([]byte, error) {
	if !s.office(a) {
		return nil, s.refuse(ctx, a, ObjectPeriod, "", ErrForbidden)
	}
	c, err := s.config(ctx, a.TenantID)
	if err != nil {
		return nil, err
	}
	p, err := s.period(c, periodStart)
	if err != nil {
		return nil, err
	}
	people, rows, err := s.summary(ctx, a, c, p)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, ps := range people {
		names[ps.UserID] = ps.Name
	}
	claims := Claims(rows, c.Commute, c.Rate)
	lines := []CSVLine{}
	for _, r := range rows {
		if r.Status == StatusVoided {
			continue
		}
		t, err := s.tripOf(r)
		if err != nil {
			return nil, err
		}
		lines = append(lines, CSVLine{Trip: t, Name: names[r.UserID], Claim: claims[r.ID]})
	}
	b, err := WriteCSV(c.Unit, lines)
	if err != nil {
		return nil, ErrInternal
	}
	if err := s.record(ctx, a, ObjectPeriod, ActExport, "", OutcomeAllowed); err != nil {
		return nil, err
	}
	return b, nil
}
