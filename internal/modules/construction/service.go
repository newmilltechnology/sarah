package construction

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/ids"
)

// Audit object types and actions. Events carry ids only.
const (
	ObjectSite   = "construction.site"
	ObjectLog    = "construction.log"
	ObjectCheck  = "construction.check"
	ObjectHazard = "construction.hazard"
	ObjectNote   = "construction.note"
	ObjectBoard  = "construction.board"

	ActCreate  = ".create"
	ActUpdate  = ".update"
	ActLeads   = ".leads"
	ActView    = ".view"
	ActList    = ".list"
	ActHistory = ".history"
	ActClear   = ".clear"
	ActPost    = ".post"
	ActRemove  = ".remove"
	ActRefused = ".refused"

	OutcomeAllowed = "allowed"
	OutcomeDenied  = "denied"
	OutcomeError   = "error"

	auditSource = "construction"
)

// Deps is what the service needs.
type Deps struct {
	Store  Store
	Writer *audit.Writer
	// FieldKey seals every free-text field: 32 bytes.
	FieldKey []byte
	// Crew reports whether a staff role works on the sites: it may read
	// sites, the board and safety checks, and write its own logs. An
	// administrator is the office and always crew.
	Crew func(authz.Role) bool
	// Office reports whether a staff role besides the administrator does
	// the office's work; nil for none. The construction build gives it to
	// the front desk (office staff).
	Office func(authz.Role) bool
	// Location is the business's time zone (settings.Location in the
	// server), for "today".
	Location func(ctx context.Context, tenantID string) (*time.Location, error)
	Now      func() time.Time
	// Kick moves pending audit records into the chain; nil for none.
	Kick func(tenantID string)
}

// auditEvent is the event a store write saves with it.
type auditEvent = audit.Event

// Service checks permission on and audits every read and write. Policy
// lives here, never in the HTTP layer.
type Service struct{ d Deps }

// New returns a Service.
func New(d Deps) (*Service, error) {
	if d.Store == nil || d.Writer == nil || len(d.FieldKey) != 32 || d.Crew == nil || d.Location == nil || d.Now == nil {
		return nil, errors.New("construction: incomplete deps")
	}
	return &Service{d: d}, nil
}

// DefaultCrew is the crew rule for a build that names no crew role: every
// staff role but an outside vendor.
func DefaultCrew(r authz.Role) bool {
	switch r {
	case authz.RoleAdmin, authz.RoleFrontDesk, authz.RoleMaintenanceTech, authz.RoleClinician:
		return true
	}
	return false
}

func signedIn(a authz.Actor) bool {
	return ids.IsUUID(a.TenantID) && ids.IsUUID(a.UserID) && !a.Disabled
}

// office is whether a may do the office's work: change sites and their
// positions, read every saved log, clear any hazard and take board notes
// down.
func (s *Service) office(a authz.Actor) bool {
	return signedIn(a) && (a.Role == authz.RoleAdmin || (s.d.Office != nil && s.d.Office(a.Role)))
}

func (s *Service) crew(a authz.Actor) bool { return s.office(a) || (signedIn(a) && s.d.Crew(a.Role)) }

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

func newID() (string, error) {
	id, err := ids.NewUUID()
	if err != nil {
		return "", ErrInternal
	}
	return id, nil
}

// --- sealing ---

func aad(kind, tenantID, id string) []byte {
	return []byte("construction." + kind + ":" + tenantID + ":" + id)
}

func (s *Service) seal(kind, tenantID, id string, v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, ErrInternal
	}
	out, err := fieldcrypt.Seal(s.d.FieldKey, b, aad(kind, tenantID, id))
	if err != nil {
		return nil, ErrInternal
	}
	return out, nil
}

func (s *Service) open(kind, tenantID, id string, sealed []byte, v any) error {
	if len(sealed) == 0 {
		return nil
	}
	b, err := fieldcrypt.Open(s.d.FieldKey, sealed, aad(kind, tenantID, id))
	if err != nil {
		return ErrInternal
	}
	if err := json.Unmarshal(b, v); err != nil {
		return ErrInternal
	}
	return nil
}

// --- checks on input ---

func text(v string, max int, required bool) bool {
	if required && strings.TrimSpace(v) == "" {
		return false
	}
	return utf8.ValidString(v) && utf8.RuneCountInString(v) <= max
}

func oneOf(v string, list []string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

const dateLayout = "2006-01-02"

func validDate(v string) bool {
	t, err := time.Parse(dateLayout, v)
	return err == nil && t.Format(dateLayout) == v
}

// today is the business's date now.
func (s *Service) today(ctx context.Context, tenantID string) (string, error) {
	loc, err := s.d.Location(ctx, tenantID)
	if err != nil || loc == nil {
		return "", ErrInternal
	}
	return s.d.Now().In(loc).Format(dateLayout), nil
}

// dateOK checks a record's date: a real date no later than tomorrow in the
// business time zone.
func (s *Service) dateOK(ctx context.Context, tenantID, v string) error {
	if !validDate(v) {
		return ErrInvalid
	}
	today, err := s.today(ctx, tenantID)
	if err != nil {
		return err
	}
	t, _ := time.Parse(dateLayout, today)
	if v > t.AddDate(0, 0, 1).Format(dateLayout) {
		return ErrInvalid
	}
	return nil
}

func validFilterDate(v string) bool { return v == "" || validDate(v) }

func validOptionalID(v string) bool { return v == "" || ids.IsUUID(v) }
