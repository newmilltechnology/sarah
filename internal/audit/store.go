package audit

import (
	"context"
	"errors"
	"sync"
)

var (
	// ErrChainConflict is returned by a Store's Append when the event's
	// PrevHash does not extend the tenant's chain: another writer appended
	// first. Nothing is written. Writer.Record retries on it.
	ErrChainConflict = errors.New("audit: prev hash does not extend the tenant's audit chain")
	// ErrMixedTenants is returned when one chained append or one batch holds
	// events for more than one tenant. Nothing is written.
	ErrMixedTenants = errors.New("audit: events in one batch belong to more than one tenant")
)

// ChainStore is a Store that can extend a tenant's chain itself, under the
// same lock it appends under, so no other writer can slip in between reading
// the head and writing.
type ChainStore interface {
	Store
	// AppendChained appends events, all for one tenant and each with At
	// already set, all or none: under the tenant's lock it reads the head
	// hash (GenesisPrevHash for an empty chain), sets each event's PrevHash
	// (the head for the first, the previous event's Hash for the rest) and
	// Hash (ComputeHash), and stores them in order. Any PrevHash or Hash
	// passed in is ignored. Mixed tenants return ErrMixedTenants and write
	// nothing; an empty slice is a no-op.
	AppendChained(ctx context.Context, events []Event) error
}

// sameTenant reports whether every event has the TenantID of the first.
func sameTenant(events []Event) bool {
	for i := 1; i < len(events); i++ {
		if events[i].TenantID != events[0].TenantID {
			return false
		}
	}
	return true
}

// chainOnto sets PrevHash and Hash of every event in place, the first
// extending head, each later one extending the event before it.
func chainOnto(head string, events []Event) {
	prev := head
	for i := range events {
		events[i].PrevHash = prev
		events[i].Hash = ComputeHash(events[i])
		prev = events[i].Hash
	}
}

// Store holds audit events, one chain per tenant. Implementations must keep
// each tenant's events in the order appended and must be safe for concurrent
// use. No database is required: a Store can be backed by anything, including
// the in-memory MemoryStore used by tests.
type Store interface {
	// Last returns the most recently appended event for tenantID, and
	// whether there was one.
	Last(ctx context.Context, tenantID string) (Event, bool, error)
	// Append adds e to the end of tenantID's chain.
	Append(ctx context.Context, e Event) error
	// All returns every event of tenantID's chain, oldest first. The
	// result belongs to the caller.
	All(ctx context.Context, tenantID string) ([]Event, error)
}

// MemoryStore is a Store that keeps chains in memory. It is safe for
// concurrent use.
type MemoryStore struct {
	mu     sync.RWMutex
	chains map[string][]Event
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{chains: make(map[string][]Event)}
}

// Last implements Store.
func (s *MemoryStore) Last(ctx context.Context, tenantID string) (Event, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	chain := s.chains[tenantID]
	if len(chain) == 0 {
		return Event{}, false, nil
	}
	return chain[len(chain)-1], true, nil
}

// Append implements Store.
func (s *MemoryStore) Append(ctx context.Context, e Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.chains[e.TenantID] = append(s.chains[e.TenantID], e)
	return nil
}

var _ ChainStore = (*MemoryStore)(nil)

// AppendChained implements ChainStore under the store's mutex.
func (s *MemoryStore) AppendChained(ctx context.Context, events []Event) error {
	if len(events) == 0 {
		return nil
	}
	if !sameTenant(events) {
		return ErrMixedTenants
	}
	batch := make([]Event, len(events))
	copy(batch, events)
	s.mu.Lock()
	defer s.mu.Unlock()
	tenant := batch[0].TenantID
	head := GenesisPrevHash
	if chain := s.chains[tenant]; len(chain) > 0 {
		head = chain[len(chain)-1].Hash
	}
	chainOnto(head, batch)
	s.chains[tenant] = append(s.chains[tenant], batch...)
	return nil
}

// All implements Store. It returns a copy, so callers cannot reach the
// store's own slice.
func (s *MemoryStore) All(ctx context.Context, tenantID string) ([]Event, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	chain := s.chains[tenantID]
	out := make([]Event, len(chain))
	copy(out, chain)
	return out, nil
}
