// Package tenants is the tenant store for newmill-platform. A tenant is one
// clinic, and the store reads and saves that clinic's security switches: it
// answers with a switches.Tenant carrying the clinic's HIPAA flag and its
// switch set, and it saves a new switch set for one clinic and nothing else.
//
// The package holds no policy. Lowering a switch on a HIPAA covered clinic is
// refused by switches.Change, and every change is audited, by the caller.
// This package does not write audit records and does not touch a database:
// internal/tenants/pgtenants is the PostgreSQL store, and MemoryStore is for
// tests.
package tenants

import (
	"context"
	"errors"
	"sync"

	"newmill-platform/internal/switches"
)

// Sentinel errors of the package. ErrInvalidID means a tenant id is not a
// lower-case canonical uuid and is returned before any lookup; ErrNotFound
// means no tenant has that id.
var (
	ErrNotFound  = errors.New("tenants: not found")
	ErrInvalidID = errors.New("tenants: invalid id")
)

// Store reads and saves one tenant's security switches. Implementations must
// be safe for concurrent use.
type Store interface {
	// Get returns the tenant with tenantID, or ErrNotFound when there is no
	// such tenant and ErrInvalidID when tenantID is not a lower-case
	// canonical uuid.
	Get(ctx context.Context, tenantID string) (switches.Tenant, error)
	// SaveSwitches replaces the switch set of tenantID with set and changes
	// nothing else about the tenant. It returns ErrNotFound when there is no
	// such tenant and ErrInvalidID when tenantID is not a lower-case
	// canonical uuid.
	SaveSwitches(ctx context.Context, tenantID string, set switches.Set) error
}

// MemoryStore is a Store that keeps tenants in memory. It is for tests and is
// safe for concurrent use.
type MemoryStore struct {
	mu   sync.RWMutex
	byID map[string]switches.Tenant
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{byID: make(map[string]switches.Tenant)}
}

// Put adds t or replaces the tenant already stored under t.ID. It returns
// ErrInvalidID when t.ID is not a lower-case canonical uuid. It is the seam
// tests use to set up a clinic with the HIPAA flag and switch set they need.
func (s *MemoryStore) Put(ctx context.Context, t switches.Tenant) error {
	if !isCanonicalUUID(t.ID) {
		return ErrInvalidID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byID[t.ID] = t
	return nil
}

// Get implements Store.
func (s *MemoryStore) Get(ctx context.Context, tenantID string) (switches.Tenant, error) {
	if !isCanonicalUUID(tenantID) {
		return switches.Tenant{}, ErrInvalidID
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.byID[tenantID]
	if !ok {
		return switches.Tenant{}, ErrNotFound
	}
	return t, nil
}

// SaveSwitches implements Store. It changes only the stored switch set, so a
// tenant's HIPAA flag is never moved by saving switches.
func (s *MemoryStore) SaveSwitches(ctx context.Context, tenantID string, set switches.Set) error {
	if !isCanonicalUUID(tenantID) {
		return ErrInvalidID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.byID[tenantID]
	if !ok {
		return ErrNotFound
	}
	t.Switches = set
	s.byID[tenantID] = t
	return nil
}

func isCanonicalUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if s[i] != '-' {
				return false
			}
			continue
		}
		if !((s[i] >= '0' && s[i] <= '9') || (s[i] >= 'a' && s[i] <= 'f')) {
			return false
		}
	}
	return true
}
