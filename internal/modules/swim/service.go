package swim

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
)

// Audit object types and actions. Events carry ids only.
const (
	ObjectProgramme = "swim.programme"
	ObjectSwimmer   = "swim.swimmer"
	ObjectMark      = "swim.mark"

	ActView    = ".view"
	ActList    = ".list"
	ActSave    = ".save"
	ActPlace   = ".place"
	ActMoveUp  = ".move_up"
	ActAdd     = ".add"
	ActReport  = ".guardian_report"
	ActRefused = ".refused"

	OutcomeAllowed = "allowed"
	OutcomeDenied  = "denied"
	OutcomeError   = "error"

	auditSource = "swim"
)

// Customers checks that the actor may see the customer: the customers
// module's own read rule. Any error refuses.
type Customers func(ctx context.Context, a authz.Actor, customerID string) error

// Deps is what the service needs.
type Deps struct {
	Store     Store
	Writer    *audit.Writer
	Customers Customers
	Now       func() time.Time
	NewID     func() (string, error) // nil: ids.NewUUID
	Kick      func(tenantID string)
}

// Service checks permission on, audits and keeps swim lessons.
type Service struct{ d Deps }

// New returns a Service.
func New(d Deps) (*Service, error) {
	if d.Store == nil || d.Writer == nil || d.Customers == nil || d.Now == nil {
		return nil, errors.New("swim: incomplete deps")
	}
	if d.NewID == nil {
		d.NewID = ids.NewUUID
	}
	return &Service{d: d}, nil
}

func signedIn(a authz.Actor) bool {
	return ids.IsUUID(a.TenantID) && ids.IsUUID(a.UserID) && !a.Disabled && a.MFAVerified && authz.KnownRole(a.Role)
}

// staff: the roles that run the pool deck: the instructors, the front desk
// and the owner.
func staff(a authz.Actor) bool {
	return signedIn(a) && (a.Role == authz.RoleAdmin || a.Role == authz.RoleFrontDesk || a.Role == authz.RoleInstructor)
}

func admin(a authz.Actor) bool { return signedIn(a) && a.Role == authz.RoleAdmin }

func (s *Service) now() time.Time { return s.d.Now().UTC().Truncate(time.Microsecond) }

func (s *Service) event(tenantID, userID, object, objectID, act, outcome string) audit.Event {
	return audit.Event{TenantID: tenantID, ActorUserID: userID, Action: object + act, ObjectType: object,
		ObjectID: objectID, Outcome: outcome, Source: auditSource, At: s.now()}
}

func (s *Service) record(ctx context.Context, a authz.Actor, object, objectID, act, outcome string) error {
	if !ids.IsUUID(a.TenantID) {
		return ErrInternal
	}
	user := a.UserID
	if !ids.IsUUID(user) {
		user = ""
	}
	if !ids.IsUUID(objectID) {
		objectID = a.TenantID
	}
	if err := s.d.Writer.Record(ctx, s.event(a.TenantID, user, object, objectID, act, outcome)); err != nil {
		return ErrInternal
	}
	return nil
}

func (s *Service) refuse(ctx context.Context, a authz.Actor, object, objectID string, cause error) error {
	if !ids.IsUUID(a.TenantID) {
		return cause
	}
	if err := s.record(ctx, a, object, objectID, ActRefused, OutcomeDenied); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

func (s *Service) kick(tenantID string) {
	if s.d.Kick != nil {
		s.d.Kick(tenantID)
	}
}

func (s *Service) programme(ctx context.Context, tenantID string) (Programme, error) {
	p, ok, err := s.d.Store.Programme(ctx, tenantID)
	if err != nil {
		return Programme{}, ErrInternal
	}
	if !ok {
		return Programme{Levels: []Level{}}, nil
	}
	return p, nil
}

// Programme is the business's levels and skills, for staff.
func (s *Service) Programme(ctx context.Context, a authz.Actor) (Programme, error) {
	if !staff(a) {
		return Programme{}, s.refuse(ctx, a, ObjectProgramme, a.TenantID, ErrForbidden)
	}
	p, err := s.programme(ctx, a.TenantID)
	if err != nil {
		return Programme{}, err
	}
	if err := s.record(ctx, a, ObjectProgramme, a.TenantID, ActView, OutcomeAllowed); err != nil {
		return Programme{}, err
	}
	return p, nil
}

func cleanName(n string) (string, bool) {
	n = strings.TrimSpace(n)
	if n == "" || !utf8.ValidString(n) || utf8.RuneCountInString(n) > MaxNameRunes || strings.ContainsAny(n, "\x00\r\n") {
		return "", false
	}
	return n, true
}

// SaveProgramme replaces the business's active levels and skills, lowest
// level first; version is the version read. A level or skill with no id
// is new and gets one; one with an id must be the business's own, and a
// skill stays under the level it was first saved in. Anything left out is
// kept, inactive. Administrators only.
func (s *Service) SaveProgramme(ctx context.Context, a authz.Actor, version int, levels []Level) (Programme, error) {
	if !admin(a) {
		return Programme{}, s.refuse(ctx, a, ObjectProgramme, a.TenantID, ErrForbidden)
	}
	if version < 0 || len(levels) > MaxLevels {
		return Programme{}, ErrInvalid
	}
	prev, err := s.programme(ctx, a.TenantID)
	if err != nil {
		return Programme{}, err
	}
	if prev.Version != version {
		return Programme{}, ErrConflict
	}
	knownLevel := map[string]bool{}
	skillLevel := map[string]string{}
	for _, l := range prev.Levels {
		knownLevel[l.ID] = true
		for _, sk := range l.Skills {
			skillLevel[sk.ID] = l.ID
		}
	}
	seen := map[string]bool{}
	out := make([]Level, 0, len(levels))
	for _, l := range levels {
		name, ok := cleanName(l.Name)
		if !ok || l.Ratio < 0 || l.Ratio > MaxRatio || len(l.Skills) > MaxSkills {
			return Programme{}, ErrInvalid
		}
		id := l.ID
		if id == "" {
			if id, err = s.d.NewID(); err != nil {
				return Programme{}, ErrInternal
			}
		} else if !ids.IsUUID(id) || !knownLevel[id] {
			return Programme{}, ErrInvalid
		}
		if seen[id] {
			return Programme{}, ErrInvalid
		}
		seen[id] = true
		lv := Level{ID: id, Name: name, Ratio: l.Ratio, Active: true, Skills: make([]Skill, 0, len(l.Skills))}
		for _, sk := range l.Skills {
			sn, ok := cleanName(sk.Name)
			if !ok {
				return Programme{}, ErrInvalid
			}
			sid := sk.ID
			if sid == "" {
				if sid, err = s.d.NewID(); err != nil {
					return Programme{}, ErrInternal
				}
			} else if !ids.IsUUID(sid) || skillLevel[sid] != id {
				return Programme{}, ErrInvalid
			}
			if seen[sid] {
				return Programme{}, ErrInvalid
			}
			seen[sid] = true
			lv.Skills = append(lv.Skills, Skill{ID: sid, Name: sn, Active: true})
		}
		out = append(out, lv)
	}
	at := s.now()
	p := KeepRetired(prev, Programme{Levels: out, Version: version + 1, UpdatedBy: a.UserID, UpdatedAt: &at})
	ev := s.event(a.TenantID, a.UserID, ObjectProgramme, a.TenantID, ActSave, OutcomeAllowed)
	if err := s.d.Store.SaveProgramme(ctx, a.TenantID, p, ev); err != nil {
		_ = s.record(ctx, a, ObjectProgramme, a.TenantID, ActSave, OutcomeError)
		if errors.Is(err, ErrConflict) {
			return Programme{}, ErrConflict
		}
		return Programme{}, ErrInternal
	}
	s.kick(a.TenantID)
	return p, nil
}

// activeLevel finds an active level and its place among the active ones.
func activeLevel(p Programme, id string) (Level, int, bool) {
	n := 0
	for _, l := range p.Levels {
		if !l.Active {
			continue
		}
		if l.ID == id {
			return l, n, true
		}
		n++
	}
	return Level{}, -1, false
}

func nextActive(p Programme, id string) (Level, bool) {
	found := false
	for _, l := range p.Levels {
		if !l.Active {
			continue
		}
		if found {
			return l, true
		}
		found = l.ID == id
	}
	return Level{}, false
}

func levelByID(p Programme, id string) (Level, bool) {
	for _, l := range p.Levels {
		if l.ID == id {
			return l, true
		}
	}
	return Level{}, false
}

func cleanGuardians(list []string, self string) ([]string, bool) {
	if len(list) > MaxGuardians {
		return nil, false
	}
	seen := map[string]bool{}
	out := []string{}
	for _, g := range list {
		if !ids.IsUUID(g) || g == self {
			return nil, false
		}
		if !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	sort.Strings(out)
	return out, true
}

// SwimmerInput enrols or updates a swimmer.
type SwimmerInput struct {
	CustomerID string   `json:"customer_id"`
	LevelID    string   `json:"level_id"`
	Guardians  []string `json:"guardians"`
	// Version is the swimmer's version read; 0 to enrol a new swimmer.
	Version int `json:"version"`
}

// SaveSwimmer enrols a customer as a swimmer at an active level, or
// updates a swimmer's guardians. Staff may enrol and change guardians; a
// change of level on a swimmer already enrolled is a placement, and
// administrators only place. The swimmer and every guardian must be
// customers the actor may see.
func (s *Service) SaveSwimmer(ctx context.Context, a authz.Actor, in SwimmerInput) (Swimmer, error) {
	if !staff(a) {
		return Swimmer{}, s.refuse(ctx, a, ObjectSwimmer, in.CustomerID, ErrForbidden)
	}
	if !ids.IsUUID(in.CustomerID) || !ids.IsUUID(in.LevelID) || in.Version < 0 {
		return Swimmer{}, ErrInvalid
	}
	guardians, ok := cleanGuardians(in.Guardians, in.CustomerID)
	if !ok {
		return Swimmer{}, ErrInvalid
	}
	for _, id := range append([]string{in.CustomerID}, guardians...) {
		if err := s.d.Customers(ctx, a, id); err != nil {
			return Swimmer{}, s.refuse(ctx, a, ObjectSwimmer, in.CustomerID, ErrNotFound)
		}
	}
	p, err := s.programme(ctx, a.TenantID)
	if err != nil {
		return Swimmer{}, err
	}
	var prev Swimmer
	if in.Version > 0 {
		prev, err = s.d.Store.Swimmer(ctx, a.TenantID, in.CustomerID)
		if errors.Is(err, ErrNotFound) {
			return Swimmer{}, ErrNotFound
		}
		if err != nil {
			return Swimmer{}, ErrInternal
		}
		if prev.Version != in.Version {
			return Swimmer{}, ErrConflict
		}
	}
	placing := in.Version == 0 || prev.LevelID != in.LevelID
	if placing {
		if in.Version > 0 && !admin(a) {
			return Swimmer{}, s.refuse(ctx, a, ObjectSwimmer, in.CustomerID, ErrForbidden)
		}
		if _, _, ok := activeLevel(p, in.LevelID); !ok {
			return Swimmer{}, ErrInvalid
		}
	}
	at := s.now()
	sw := Swimmer{CustomerID: in.CustomerID, LevelID: in.LevelID, Guardians: guardians, Version: in.Version + 1,
		UpdatedBy: a.UserID, UpdatedAt: &at}
	var move *Move
	act := ActSave
	if placing {
		id, err := s.d.NewID()
		if err != nil {
			return Swimmer{}, ErrInternal
		}
		move = &Move{ID: id, CustomerID: in.CustomerID, Kind: MovePlaced, FromLevel: prev.LevelID, ToLevel: in.LevelID,
			By: a.UserID, At: at}
		act = ActPlace
	}
	ev := s.event(a.TenantID, a.UserID, ObjectSwimmer, in.CustomerID, act, OutcomeAllowed)
	if err := s.d.Store.SaveSwimmer(ctx, a.TenantID, sw, move, ev); err != nil {
		_ = s.record(ctx, a, ObjectSwimmer, in.CustomerID, act, OutcomeError)
		if errors.Is(err, ErrConflict) {
			return Swimmer{}, ErrConflict
		}
		return Swimmer{}, ErrInternal
	}
	s.kick(a.TenantID)
	return sw, nil
}

func (s *Service) swimmer(ctx context.Context, a authz.Actor, customerID string) (Swimmer, error) {
	if !ids.IsUUID(customerID) {
		return Swimmer{}, ErrInvalid
	}
	if err := s.d.Customers(ctx, a, customerID); err != nil {
		return Swimmer{}, s.refuse(ctx, a, ObjectSwimmer, customerID, ErrNotFound)
	}
	sw, err := s.d.Store.Swimmer(ctx, a.TenantID, customerID)
	if errors.Is(err, ErrNotFound) {
		return Swimmer{}, ErrNotFound
	}
	if err != nil {
		return Swimmer{}, ErrInternal
	}
	return sw, nil
}

// MarkInput is one assessment.
type MarkInput struct {
	SkillID string `json:"skill_id"`
	Mark    string `json:"mark"`
}

// AddMark records a mark on an active skill of the swimmer's level.
func (s *Service) AddMark(ctx context.Context, a authz.Actor, customerID string, in MarkInput) (Mark, error) {
	if !staff(a) {
		return Mark{}, s.refuse(ctx, a, ObjectMark, customerID, ErrForbidden)
	}
	if !ids.IsUUID(in.SkillID) || !ValidMark(in.Mark) {
		return Mark{}, ErrInvalid
	}
	sw, err := s.swimmer(ctx, a, customerID)
	if err != nil {
		return Mark{}, err
	}
	p, err := s.programme(ctx, a.TenantID)
	if err != nil {
		return Mark{}, err
	}
	lv, ok := levelByID(p, sw.LevelID)
	if !ok {
		return Mark{}, ErrInvalid
	}
	found := false
	for _, sk := range lv.Skills {
		if sk.ID == in.SkillID && sk.Active {
			found = true
		}
	}
	if !found {
		return Mark{}, ErrInvalid
	}
	id, err := s.d.NewID()
	if err != nil {
		return Mark{}, ErrInternal
	}
	m := Mark{ID: id, CustomerID: customerID, SkillID: in.SkillID, Mark: in.Mark, By: a.UserID, At: s.now()}
	if err := s.d.Store.AddMark(ctx, a.TenantID, m, s.event(a.TenantID, a.UserID, ObjectMark, id, ActAdd, OutcomeAllowed)); err != nil {
		_ = s.record(ctx, a, ObjectMark, customerID, ActAdd, OutcomeError)
		return Mark{}, ErrInternal
	}
	s.kick(a.TenantID)
	return m, nil
}

// progress works out a swimmer's report from the stored records.
func (s *Service) progress(ctx context.Context, tenantID string, sw Swimmer) (Progress, error) {
	p, err := s.programme(ctx, tenantID)
	if err != nil {
		return Progress{}, err
	}
	marks, err := s.d.Store.Marks(ctx, tenantID, sw.CustomerID)
	if err != nil {
		return Progress{}, ErrInternal
	}
	moves, err := s.d.Store.Moves(ctx, tenantID, sw.CustomerID)
	if err != nil {
		return Progress{}, ErrInternal
	}
	return Report(p, sw, marks, moves), nil
}

// Report is a swimmer's progress from the programme, the swimmer's marks
// and moves (any order). Only marks given since the swimmer last changed
// level count: a skill shown at an old level is shown again at the new.
// Ready is true when the level has at least one active skill, every one
// is achieved, and there is an active level above.
func Report(p Programme, sw Swimmer, marks []Mark, moves []Move) Progress {
	sort.SliceStable(marks, func(i, j int) bool { return marks[i].At.Before(marks[j].At) })
	sort.SliceStable(moves, func(i, j int) bool { return moves[i].At.Before(moves[j].At) })
	var since time.Time
	if len(moves) > 0 {
		since = moves[len(moves)-1].At
	}
	latest := map[string]Mark{}
	for _, m := range marks {
		if !m.At.Before(since) {
			latest[m.SkillID] = m
		}
	}
	out := Progress{Swimmer: sw, Skills: []SkillProgress{}, Moves: moves}
	if out.Moves == nil {
		out.Moves = []Move{}
	}
	lv, ok := levelByID(p, sw.LevelID)
	if !ok {
		return out
	}
	out.LevelName = lv.Name
	all := true
	n := 0
	for _, sk := range lv.Skills {
		if !sk.Active {
			continue
		}
		n++
		sp := SkillProgress{SkillID: sk.ID, Name: sk.Name}
		if m, ok := latest[sk.ID]; ok {
			at := m.At
			sp.Mark, sp.At = m.Mark, &at
		}
		if sp.Mark != MarkAchieved {
			all = false
		}
		out.Skills = append(out.Skills, sp)
	}
	if next, ok := nextActive(p, lv.ID); ok && lv.Active {
		out.NextLevel = next.Name
		out.Ready = all && n > 0
	}
	return out
}

// Progress is a swimmer's report, for staff.
func (s *Service) Progress(ctx context.Context, a authz.Actor, customerID string) (Progress, error) {
	if !staff(a) {
		return Progress{}, s.refuse(ctx, a, ObjectSwimmer, customerID, ErrForbidden)
	}
	sw, err := s.swimmer(ctx, a, customerID)
	if err != nil {
		return Progress{}, err
	}
	pr, err := s.progress(ctx, a.TenantID, sw)
	if err != nil {
		return Progress{}, err
	}
	if err := s.record(ctx, a, ObjectSwimmer, customerID, ActView, OutcomeAllowed); err != nil {
		return Progress{}, err
	}
	return pr, nil
}

// Swimmers is every swimmer of the business, for staff: ids and levels
// only (the window joins the customers list for names). A swimmer the
// actor may not see as a customer is left out.
func (s *Service) Swimmers(ctx context.Context, a authz.Actor) ([]Swimmer, error) {
	if !staff(a) {
		return nil, s.refuse(ctx, a, ObjectSwimmer, a.TenantID, ErrForbidden)
	}
	list, err := s.d.Store.Swimmers(ctx, a.TenantID)
	if err != nil {
		return nil, ErrInternal
	}
	out := make([]Swimmer, 0, len(list))
	for _, sw := range list {
		if s.d.Customers(ctx, a, sw.CustomerID) == nil {
			out = append(out, sw)
		}
	}
	if err := s.record(ctx, a, ObjectSwimmer, a.TenantID, ActList, OutcomeAllowed); err != nil {
		return nil, err
	}
	return out, nil
}

// MoveUp moves a ready swimmer to the next active level; version is the
// swimmer's version read. A swimmer not ready is ErrNotReady.
func (s *Service) MoveUp(ctx context.Context, a authz.Actor, customerID string, version int) (Swimmer, error) {
	if !staff(a) {
		return Swimmer{}, s.refuse(ctx, a, ObjectSwimmer, customerID, ErrForbidden)
	}
	sw, err := s.swimmer(ctx, a, customerID)
	if err != nil {
		return Swimmer{}, err
	}
	if sw.Version != version {
		return Swimmer{}, ErrConflict
	}
	pr, err := s.progress(ctx, a.TenantID, sw)
	if err != nil {
		return Swimmer{}, err
	}
	p, err := s.programme(ctx, a.TenantID)
	if err != nil {
		return Swimmer{}, err
	}
	next, ok := nextActive(p, sw.LevelID)
	if !pr.Ready || !ok {
		return Swimmer{}, ErrNotReady
	}
	id, err := s.d.NewID()
	if err != nil {
		return Swimmer{}, ErrInternal
	}
	at := s.now()
	from := sw.LevelID
	sw.LevelID, sw.Version, sw.UpdatedBy, sw.UpdatedAt = next.ID, sw.Version+1, a.UserID, &at
	mv := &Move{ID: id, CustomerID: customerID, Kind: MoveUp, FromLevel: from, ToLevel: next.ID, By: a.UserID, At: at}
	ev := s.event(a.TenantID, a.UserID, ObjectSwimmer, customerID, ActMoveUp, OutcomeAllowed)
	if err := s.d.Store.SaveSwimmer(ctx, a.TenantID, sw, mv, ev); err != nil {
		_ = s.record(ctx, a, ObjectSwimmer, customerID, ActMoveUp, OutcomeError)
		if errors.Is(err, ErrConflict) {
			return Swimmer{}, ErrConflict
		}
		return Swimmer{}, ErrInternal
	}
	s.kick(a.TenantID)
	return sw, nil
}

// GuardianReport is the progress of every swimmer a guardian acts for.
// It takes no staff actor: the caller (the customer portal, the phone's
// customer door) has already signed the guardian in and passes their
// customer id. It is audited under the guardian's own id.
func (s *Service) GuardianReport(ctx context.Context, tenantID, guardianID string) ([]Progress, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(guardianID) {
		return nil, ErrInvalid
	}
	list, err := s.d.Store.ByGuardian(ctx, tenantID, guardianID)
	if err != nil {
		return nil, ErrInternal
	}
	out := make([]Progress, 0, len(list))
	for _, sw := range list {
		pr, err := s.progress(ctx, tenantID, sw)
		if err != nil {
			return nil, err
		}
		// A guardian sees the level and skills, never who marked them.
		pr.Swimmer.Guardians, pr.Swimmer.UpdatedBy = []string{}, ""
		for i := range pr.Moves {
			pr.Moves[i].By = ""
		}
		out = append(out, pr)
	}
	ev := s.event(tenantID, "", ObjectSwimmer, guardianID, ActReport, OutcomeAllowed)
	if err := s.d.Writer.Record(ctx, ev); err != nil {
		return nil, ErrInternal
	}
	return out, nil
}

// ActsFor reports, as nil, that guardianID may act for attendeeID: they
// are the same customer, or guardianID is on attendeeID's guardian list.
// It is the classes module's guardian check (classes.ActsFor), for the
// customer portal, where the guardian is already signed in; it returns no
// data, so it records no event. Anything else refuses.
func (s *Service) ActsFor(ctx context.Context, tenantID, guardianID, attendeeID string) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(guardianID) || !ids.IsUUID(attendeeID) {
		return ErrInvalid
	}
	if guardianID == attendeeID {
		return nil
	}
	sw, err := s.d.Store.Swimmer(ctx, tenantID, attendeeID)
	if err != nil {
		return ErrNotFound
	}
	for _, g := range sw.Guardians {
		if g == guardianID {
			return nil
		}
	}
	return ErrNotFound
}

// Eligible reports, as nil, that attendeeID is a swimmer at the level
// levelRef: the classes module's level check (classes.Eligible) for a
// class taught at one level. Anything else refuses.
func (s *Service) Eligible(ctx context.Context, tenantID, attendeeID, levelRef string) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(attendeeID) || levelRef == "" {
		return ErrInvalid
	}
	sw, err := s.d.Store.Swimmer(ctx, tenantID, attendeeID)
	if err != nil || sw.LevelID != levelRef {
		return ErrNotFound
	}
	return nil
}

// Dependents are the swimmers guardianID is a guardian of, by customer
// id: who a guardian may book a class for, beside themself. No data but
// the ids, so it records no event.
func (s *Service) Dependents(ctx context.Context, tenantID, guardianID string) ([]string, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(guardianID) {
		return nil, ErrInvalid
	}
	list, err := s.d.Store.ByGuardian(ctx, tenantID, guardianID)
	if err != nil {
		return nil, ErrInternal
	}
	out := make([]string, 0, len(list))
	for _, sw := range list {
		out = append(out, sw.CustomerID)
	}
	return out, nil
}
