package users

import (
	"context"
	"sort"
)

// Lister lists a clinic's users. It is separate from Store so stores and
// fakes that do not list keep compiling; the server lists staff only when its
// store implements it.
type Lister interface {
	ListByTenant(ctx context.Context, tenantID string) ([]User, error)
}

var _ Lister = (*MemoryStore)(nil)

// ListByTenant implements Lister: the clinic's users ordered by display name,
// then id.
func (s *MemoryStore) ListByTenant(ctx context.Context, tenantID string) ([]User, error) {
	if !isCanonicalUUID(tenantID) {
		return nil, ErrInvalidID
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []User
	for _, u := range s.byID {
		if u.TenantID == tenantID {
			out = append(out, u)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DisplayName != out[j].DisplayName {
			return out[i].DisplayName < out[j].DisplayName
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}
