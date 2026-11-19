// Package careteam keeps a clinic's care-team memberships: which clinician is
// on which client's care team, from when, and until when. A membership is
// never deleted; ending it sets EndedAt, so the history stays. At most one
// active membership exists for one clinic, clinician and client.
//
// Every id is a lower-case canonical uuid (package ids). Members carry ids
// and times only, never a name or any content.
package careteam

import (
	"context"
	"errors"
	"sync"
	"time"

	"newmill-platform/internal/ids"
)

var (
	// ErrInvalidID is returned when a tenant, clinician, client or member id
	// is not a lower-case canonical uuid.
	ErrInvalidID = errors.New("careteam: id is not a lower-case canonical uuid")
	// ErrNotFound is returned when no membership with that id exists in the
	// clinic.
	ErrNotFound = errors.New("careteam: membership not found")
	// ErrAlreadyActive is returned by Add when an active membership already
	// exists for the same clinic, clinician and client.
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
)

// Member is one care-team membership.
type Member struct {
	ID          string
	TenantID    string
	ClinicianID string
	ClientRef   string
	StartedAt   time.Time
	EndedAt     *time.Time
}

// Active reports whether the membership has not ended.
func (m Member) Active() bool { return m.EndedAt == nil }

// Store keeps memberships. Implementations must be safe for concurrent use.
type Store interface {
	// Add starts membership memberID at at. The caller chooses the id, so it
	// can be audited before the membership exists. It returns
	// ErrAlreadyActive when an active one exists for the same three ids.
	Add(ctx context.Context, memberID, tenantID, clinicianID, clientRef string, at time.Time) (Member, error)
	// End ends the membership memberID at at. It returns ErrNotFound when
	// the clinic has no such membership and ErrAlreadyEnded when it has
	// already ended.
	End(ctx context.Context, tenantID, memberID string, at time.Time) error
	// ListActiveForClient returns the clinic's active memberships for
	// clientRef, oldest first.
	ListActiveForClient(ctx context.Context, tenantID, clientRef string) ([]Member, error)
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

// CheckAdd refuses the arguments of a Store's Add before anything is
// written. Stores call it first.
func CheckAdd(memberID, tenantID, clinicianID, clientRef string, at time.Time) error {
	if err := CheckIDs(memberID, tenantID, clinicianID, clientRef); err != nil {
		return err
	}
	if at.IsZero() {
		return ErrNoTime
	}
	return nil
}

// CheckEnd refuses the arguments of a Store's End before anything is
// written. Stores call it first.
func CheckEnd(tenantID, memberID string, at time.Time) error {
	if err := CheckIDs(tenantID, memberID); err != nil {
		return err
	}
	if at.IsZero() {
		return ErrNoTime
	}
	return nil
}

// MemoryStore is a Store in memory, for tests. It is safe for concurrent
// use.
type MemoryStore struct {
	mu      sync.Mutex
	members []Member
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore { return &MemoryStore{} }

// Add implements Store.
func (s *MemoryStore) Add(ctx context.Context, memberID, tenantID, clinicianID, clientRef string, at time.Time) (Member, error) {
	if err := CheckAdd(memberID, tenantID, clinicianID, clientRef, at); err != nil {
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
	return m, nil
}

// End implements Store.
func (s *MemoryStore) End(ctx context.Context, tenantID, memberID string, at time.Time) error {
	if err := CheckEnd(tenantID, memberID, at); err != nil {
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
