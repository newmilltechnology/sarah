// Package careteam keeps a clinic's care-team memberships: which clinician is
// on which client's care team, from when, and until when. A membership is
// never deleted; ending it sets EndedAt, so the history stays. At most one
// active membership exists for one clinic, clinician and client.
//
// Every change is saved together with its audit event, as a pending outbox
// row (migration 0012; Nicky, 2026-11-19). An addition grants nothing until a
// relay has moved its event into the hash chain; an end takes effect at once
// and only its record waits.
//
// Every id is a lower-case canonical uuid (package ids). Members carry ids
// and times only, never a name or any content.
package careteam

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/ids"
)

var (
	// ErrInvalidID is returned when a tenant, clinician, client or member id
	// is not a lower-case canonical uuid.
	ErrInvalidID = errors.New("careteam: id is not a lower-case canonical uuid")
	// ErrNotFound is returned when no membership with that id exists in the
	// clinic.
	ErrNotFound = errors.New("careteam: membership not found")
	// ErrAlreadyActive is returned by Add when an active or pending
	// membership already exists for the same clinic, clinician and client.
	ErrAlreadyActive = errors.New("careteam: an active membership already exists")
	// ErrAlreadyEnded is returned by End when the membership has already
	// ended.
	ErrAlreadyEnded = errors.New("careteam: membership already ended")
	// ErrEndBeforeStart is returned by End when the end time is before the
	// membership's start.
	ErrEndBeforeStart = errors.New("careteam: end time is before the start")
	// ErrDuplicateID is returned by Add when a membership already has that id.
	ErrDuplicateID = errors.New("careteam: membership id already used")
	// ErrNoTime is returned when Add or End is given a zero time.
	ErrNoTime = errors.New("careteam: time is zero")
	// ErrBadEvent is returned when Add or End is given an audit event for
	// another clinic, or one missing its action, object type, outcome or
	// time. Nothing is saved.
	ErrBadEvent = errors.New("careteam: audit event does not fit the change")
)

// Member is one care-team membership. ActivatedAt is nil while the
// addition's audit record is still pending: a pending membership grants
// nothing.
type Member struct {
	ID          string
	TenantID    string
	ClinicianID string
	ClientRef   string
	StartedAt   time.Time
	EndedAt     *time.Time
	ActivatedAt *time.Time
}

// Active reports whether the membership has not ended. A pending one is
// active in this sense: it blocks a second Add for the same three ids.
func (m Member) Active() bool { return m.EndedAt == nil }

// Pending reports whether the membership has not ended and its addition's
// audit record is not yet in the chain.
func (m Member) Pending() bool { return m.EndedAt == nil && m.ActivatedAt == nil }

// Store keeps memberships. Implementations must be safe for concurrent use.
//
// Add and End save the change and its audit event, as a pending outbox row,
// in one transaction: a refused change saves neither.
type Store interface {
	// Add starts membership memberID at at, pending until e is in the
	// chain. The caller chooses the id, so the event can name it. It
	// returns ErrAlreadyActive when an active or pending one exists for the
	// same three ids.
	Add(ctx context.Context, memberID, tenantID, clinicianID, clientRef string, at time.Time, e audit.Event) (Member, error)
	// End ends the membership memberID at at, at once, and saves e as
	// pending. It returns ErrNotFound when the clinic has no such
	// membership and ErrAlreadyEnded when it has already ended.
	End(ctx context.Context, tenantID, memberID string, at time.Time, e audit.Event) error
	// ListActiveForClient returns the clinic's memberships for clientRef
	// that have not ended, pending ones included (ActivatedAt nil), oldest
	// first.
	ListActiveForClient(ctx context.Context, tenantID, clientRef string) ([]Member, error)
	// PendingForTenant returns the clinic's pending additions and the ended
	// memberships whose end is not yet in the chain, oldest first.
	PendingForTenant(ctx context.Context, tenantID string) ([]Member, error)
}

// stamp is the time a store keeps: UTC in whole microseconds, as PostgreSQL
// timestamptz does.
func stamp(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// CheckIDs returns ErrInvalidID unless every id is a lower-case canonical
// uuid. Stores call it before any query.
func CheckIDs(idList ...string) error {
	for _, id := range idList {
		if !ids.IsUUID(id) {
			return ErrInvalidID
		}
	}
	return nil
}

// CheckEvent refuses an audit event for another clinic, or one missing its
// action, object type, outcome or time. Stores call it before anything is
// written.
func CheckEvent(tenantID string, e audit.Event) error {
	if e.TenantID != tenantID || e.Action == "" || e.ObjectType == "" || e.Outcome == "" || e.At.IsZero() {
		return ErrBadEvent
	}
	return nil
}

// CheckAdd refuses the arguments of a Store's Add before anything is
// written. Stores call it first.
func CheckAdd(memberID, tenantID, clinicianID, clientRef string, at time.Time, e audit.Event) error {
	if err := CheckIDs(memberID, tenantID, clinicianID, clientRef); err != nil {
		return err
	}
	if at.IsZero() {
		return ErrNoTime
	}
	return CheckEvent(tenantID, e)
}

// CheckEnd refuses the arguments of a Store's End before anything is
// written. Stores call it first.
func CheckEnd(tenantID, memberID string, at time.Time, e audit.Event) error {
	if err := CheckIDs(tenantID, memberID); err != nil {
		return err
	}
	if at.IsZero() {
		return ErrNoTime
	}
	return CheckEvent(tenantID, e)
}

// memPending is one of MemoryStore's pending audit events: its stand-in for
// an audit_outbox row.
type memPending struct {
	p         audit.PendingEvent
	delivered bool
}

// MemoryStore is a Store in memory, for tests, and an audit.Outbox over its
// own pending list, delivering into an audit.MemoryStore chain. It is safe
// for concurrent use.
type MemoryStore struct {
	mu      sync.Mutex
	members []Member
	pending []memPending
	nextID  int64
	chain   *audit.MemoryStore
}

var (
	_ Store        = (*MemoryStore)(nil)
	_ audit.Outbox = (*MemoryStore)(nil)
)

// NewMemoryStore returns an empty MemoryStore with a chain of its own.
func NewMemoryStore() *MemoryStore { return NewMemoryStoreWithChain(audit.NewMemoryStore()) }

// NewMemoryStoreWithChain returns an empty MemoryStore whose outbox delivers
// into chain.
func NewMemoryStoreWithChain(chain *audit.MemoryStore) *MemoryStore {
	return &MemoryStore{chain: chain}
}

// enqueue saves e as pending; the caller holds s.mu.
func (s *MemoryStore) enqueue(e audit.Event, activates string) {
	s.nextID++
	e.PrevHash, e.Hash = "", ""
	e.At = stamp(e.At)
	s.pending = append(s.pending, memPending{p: audit.PendingEvent{ID: s.nextID, Event: e, ActivatesMember: activates}})
}

// Add implements Store.
func (s *MemoryStore) Add(ctx context.Context, memberID, tenantID, clinicianID, clientRef string, at time.Time, e audit.Event) (Member, error) {
	if err := CheckAdd(memberID, tenantID, clinicianID, clientRef, at, e); err != nil {
		return Member{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.members {
		if m.ID == memberID {
			return Member{}, ErrDuplicateID
		}
		if m.Active() && m.TenantID == tenantID && m.ClinicianID == clinicianID && m.ClientRef == clientRef {
			return Member{}, ErrAlreadyActive
		}
	}
	m := Member{ID: memberID, TenantID: tenantID, ClinicianID: clinicianID, ClientRef: clientRef, StartedAt: stamp(at)}
	s.members = append(s.members, m)
	s.enqueue(e, memberID)
	return m, nil
}

// End implements Store.
func (s *MemoryStore) End(ctx context.Context, tenantID, memberID string, at time.Time, e audit.Event) error {
	if err := CheckEnd(tenantID, memberID, at, e); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.members {
		m := &s.members[i]
		if m.TenantID != tenantID || m.ID != memberID {
			continue
		}
		if !m.Active() {
			return ErrAlreadyEnded
		}
		end := stamp(at)
		if end.Before(m.StartedAt) {
			return ErrEndBeforeStart
		}
		m.EndedAt = &end
		s.enqueue(e, "")
		return nil
	}
	return ErrNotFound
}

// ListActiveForClient implements Store.
func (s *MemoryStore) ListActiveForClient(ctx context.Context, tenantID, clientRef string) ([]Member, error) {
	if err := CheckIDs(tenantID, clientRef); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Member
	for _, m := range s.members {
		if m.Active() && m.TenantID == tenantID && m.ClientRef == clientRef {
			out = append(out, m)
		}
	}
	return out, nil
}

// PendingForTenant implements Store.
func (s *MemoryStore) PendingForTenant(ctx context.Context, tenantID string) ([]Member, error) {
	if err := CheckIDs(tenantID); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	waiting := make(map[string]bool)
	for _, q := range s.pending {
		if !q.delivered && q.p.Event.TenantID == tenantID && q.p.Event.ObjectType == ObjectType {
			waiting[q.p.Event.ObjectID] = true
		}
	}
	var out []Member
	for _, m := range s.members {
		if m.TenantID == tenantID && (m.Pending() || (!m.Active() && waiting[m.ID])) {
			out = append(out, m)
		}
	}
	return out, nil
}

// Pending implements audit.Outbox.
func (s *MemoryStore) Pending(ctx context.Context, tenantID string, limit int) ([]audit.PendingEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []audit.PendingEvent
	for _, q := range s.pending {
		if limit > 0 && len(out) >= limit {
			break
		}
		if !q.delivered && q.p.Event.TenantID == tenantID {
			out = append(out, q.p)
		}
	}
	return out, nil
}

// Deliver implements audit.Outbox: under the store's mutex it chains the
// named pending events of tenantID, oldest id first, in one AppendChained
// call, marks them delivered and activates the memberships they name.
func (s *MemoryStore) Deliver(ctx context.Context, tenantID string, idList []int64) (int, error) {
	want := make(map[int64]bool, len(idList))
	for _, id := range idList {
		want[id] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var picked []int
	for i, q := range s.pending {
		if want[q.p.ID] && !q.delivered && q.p.Event.TenantID == tenantID {
			picked = append(picked, i)
		}
	}
	if len(picked) == 0 {
		return 0, nil
	}
	sort.Slice(picked, func(a, b int) bool { return s.pending[picked[a]].p.ID < s.pending[picked[b]].p.ID })
	events := make([]audit.Event, len(picked))
	for i, idx := range picked {
		events[i] = s.pending[idx].p.Event
	}
	if err := s.chain.AppendChained(ctx, events); err != nil {
		return 0, err
	}
	for _, idx := range picked {
		q := &s.pending[idx]
		q.delivered = true
		if q.p.ActivatesMember == "" {
			continue
		}
		for j := range s.members {
			m := &s.members[j]
			if m.TenantID == tenantID && m.ID == q.p.ActivatesMember && m.ActivatedAt == nil {
				at := q.p.Event.At
				m.ActivatedAt = &at
			}
		}
	}
	return len(picked), nil
}
