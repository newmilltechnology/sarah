package audit

import (
	"context"
	"sync"
)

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
