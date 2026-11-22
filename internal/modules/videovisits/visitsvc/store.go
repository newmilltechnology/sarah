package visitsvc

import (
	"context"
	"errors"
	"sync"
	"time"

	"newmill-platform/internal/modules/videovisits"
)

var (
	// ErrLiveVisitExists means the appointment already has a visit that is
	// scheduled, waiting or in progress. The database refuses the same thing
	// with the video_visits_one_live index.
	ErrLiveVisitExists = errors.New("visitsvc: appointment already has a live visit")

	// ErrNotSynthetic means a visit or token without Synthetic true was
	// offered to a MemoryStore, which the Synthetic-Data Rule v1 forbids.
	ErrNotSynthetic = errors.New("visitsvc: record must carry Synthetic true")

	// ErrStoreNotFound means Update named a visit the store does not hold.
	ErrStoreNotFound = errors.New("visitsvc: no such record")
)

// Store keeps visits and join tokens. Every method is scoped to one tenant.
// Implementations must be safe for concurrent use.
//
// CreateVisit stores a new visit together with its join tokens, all or
// nothing, and returns ErrLiveVisitExists when the appointment already has a
// live visit. UseToken marks a token used at the given time only if it is not
// used yet, and reports whether it did, so two joins racing on one token
// cannot both win.
type Store interface {
	GetVisit(ctx context.Context, tenantID, visitID string) (videovisits.Visit, bool, error)
	LiveVisit(ctx context.Context, tenantID, apptID string) (videovisits.Visit, bool, error)
	CreateVisit(ctx context.Context, v videovisits.Visit, tokens []videovisits.JoinToken) error
	UpdateVisit(ctx context.Context, v videovisits.Visit) error
	TokenByHash(ctx context.Context, tenantID string, hash [32]byte) (videovisits.JoinToken, bool, error)
	UseToken(ctx context.Context, tenantID, tokenID string, at time.Time) (bool, error)
}

type key struct{ tenantID, id string }

// MemoryStore is an in-memory Store for tests. It keeps private copies, so a
// caller cannot reach its records through values passed in or returned.
type MemoryStore struct {
	mu     sync.Mutex
	visits map[key]videovisits.Visit
	tokens map[key]videovisits.JoinToken
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{visits: map[key]videovisits.Visit{}, tokens: map[key]videovisits.JoinToken{}}
}

func copyTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := *t
	return &c
}

func copyVisit(v videovisits.Visit) videovisits.Visit {
	v.OpenedAt = copyTime(v.OpenedAt)
	v.EndedAt = copyTime(v.EndedAt)
	return v
}

func copyToken(t videovisits.JoinToken) videovisits.JoinToken {
	t.UsedAt = copyTime(t.UsedAt)
	return t
}

func live(s videovisits.Status) bool {
	return s == videovisits.Scheduled || s == videovisits.Waiting || s == videovisits.InProgress
}

// GetVisit returns the visit, if the tenant has it.
func (m *MemoryStore) GetVisit(ctx context.Context, tenantID, visitID string) (videovisits.Visit, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.visits[key{tenantID, visitID}]
	return copyVisit(v), ok, nil
}

// LiveVisit returns the appointment's live visit, if it has one.
func (m *MemoryStore) LiveVisit(ctx context.Context, tenantID, apptID string) (videovisits.Visit, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, v := range m.visits {
		if k.tenantID == tenantID && v.AppointmentID == apptID && live(v.Status) {
			return copyVisit(v), true, nil
		}
	}
	return videovisits.Visit{}, false, nil
}

// CreateVisit stores v and its tokens, or nothing.
func (m *MemoryStore) CreateVisit(ctx context.Context, v videovisits.Visit, tokens []videovisits.JoinToken) error {
	if !v.Synthetic {
		return ErrNotSynthetic
	}
	for _, t := range tokens {
		if !t.Synthetic {
			return ErrNotSynthetic
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, o := range m.visits {
		if k.tenantID == v.TenantID && o.AppointmentID == v.AppointmentID && live(o.Status) {
			return ErrLiveVisitExists
		}
	}
	m.visits[key{v.TenantID, v.ID}] = copyVisit(v)
	for _, t := range tokens {
		m.tokens[key{t.TenantID, t.ID}] = copyToken(t)
	}
	return nil
}

// UpdateVisit replaces a stored visit.
func (m *MemoryStore) UpdateVisit(ctx context.Context, v videovisits.Visit) error {
	if !v.Synthetic {
		return ErrNotSynthetic
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := key{v.TenantID, v.ID}
	if _, ok := m.visits[k]; !ok {
		return ErrStoreNotFound
	}
	m.visits[k] = copyVisit(v)
	return nil
}

// TokenByHash returns the tenant's token with this hash, if any.
func (m *MemoryStore) TokenByHash(ctx context.Context, tenantID string, hash [32]byte) (videovisits.JoinToken, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, t := range m.tokens {
		if k.tenantID == tenantID && t.Hash == hash {
			return copyToken(t), true, nil
		}
	}
	return videovisits.JoinToken{}, false, nil
}

// UseToken marks the token used at at, once.
func (m *MemoryStore) UseToken(ctx context.Context, tenantID, tokenID string, at time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := key{tenantID, tokenID}
	t, ok := m.tokens[k]
	if !ok || t.UsedAt != nil {
		return false, nil
	}
	t.UsedAt = &at
	m.tokens[k] = t
	return true, nil
}
