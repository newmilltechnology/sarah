package users

import (
	"context"
	"strings"
	"sync"

	"newmill-platform/internal/authz"
)

type Store interface {
	Create(ctx context.Context, u User) error
	FindByEmail(ctx context.Context, tenantID, email string) (User, error)
	Get(ctx context.Context, tenantID, id string) (User, error)
	AdvanceTOTPStep(ctx context.Context, tenantID, userID string, step int64) (bool, error)
}

type MemoryStore struct {
	mu        sync.RWMutex
	byID      map[string]User
	byEmail   map[string]string
	lastSteps map[string]int64
	invites   *[]memInvite
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		byID:      make(map[string]User),
		byEmail:   make(map[string]string),
		lastSteps: make(map[string]int64),
	}
}

func (s *MemoryStore) Create(ctx context.Context, u User) error {
	if !isCanonicalUUID(u.TenantID) || !isCanonicalUUID(u.ID) {
		return ErrInvalidID
	}
	email := NormalizeEmail(u.Email)
	if email == "" || strings.TrimSpace(u.DisplayName) == "" || u.PasswordHash == "" {
		return ErrInvalidUser
	}
	if !validRole(u.Role) {
		return ErrInvalidUser
	}
	u.Email = email

	s.mu.Lock()
	defer s.mu.Unlock()

	emailKey := scopedKey(u.TenantID, email)
	if _, ok := s.byEmail[emailKey]; ok {
		return ErrDuplicateEmail
	}
	idKey := scopedKey(u.TenantID, u.ID)
	if _, ok := s.byID[idKey]; ok {
		return ErrDuplicateEmail
	}
	s.byID[idKey] = u
	s.byEmail[emailKey] = u.ID
	return nil
}

func (s *MemoryStore) FindByEmail(ctx context.Context, tenantID, email string) (User, error) {
	if !isCanonicalUUID(tenantID) {
		return User{}, ErrInvalidID
	}
	email = NormalizeEmail(email)
	if email == "" {
		return User{}, ErrInvalidUser
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	id, ok := s.byEmail[scopedKey(tenantID, email)]
	if !ok {
		return User{}, ErrNotFound
	}
	u, ok := s.byID[scopedKey(tenantID, id)]
	if !ok {
		return User{}, ErrNotFound
	}
	return u, nil
}

func (s *MemoryStore) Get(ctx context.Context, tenantID, id string) (User, error) {
	if !isCanonicalUUID(tenantID) || !isCanonicalUUID(id) {
		return User{}, ErrInvalidID
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	u, ok := s.byID[scopedKey(tenantID, id)]
	if !ok {
		return User{}, ErrNotFound
	}
	return u, nil
}

func (s *MemoryStore) AdvanceTOTPStep(ctx context.Context, tenantID, userID string, step int64) (bool, error) {
	if !isCanonicalUUID(tenantID) || !isCanonicalUUID(userID) {
		return false, ErrInvalidID
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	key := scopedKey(tenantID, userID)
	if _, ok := s.byID[key]; !ok {
		return false, ErrNotFound
	}
	if step <= s.lastSteps[key] {
		return false, nil
	}
	s.lastSteps[key] = step
	return true, nil
}

func validRole(role authz.Role) bool {
	switch role {
	case authz.RoleAdmin, authz.RoleClinician, authz.RoleFrontDesk:
		return true
	}
	return false
}

func scopedKey(tenantID, value string) string {
	return tenantID + "\x00" + value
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
