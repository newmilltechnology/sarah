package session

import (
	"context"
	"sync"
	"time"
)

type Store interface {
	Create(ctx context.Context, session Session) error
	Get(ctx context.Context, tenantID, id string) (Session, error)
	Touch(ctx context.Context, tenantID, id string, at time.Time) error
	Revoke(ctx context.Context, tenantID, id string, at time.Time) error
	RevokeAllForUser(ctx context.Context, tenantID, userID string, at time.Time) error
	MarkMFAVerified(ctx context.Context, tenantID, id string, at time.Time) error
	AddMFAFailure(ctx context.Context, tenantID, id string) (int, error)
}

type MemoryStore struct {
	mu       sync.RWMutex
	sessions map[string]Session
	failures map[string]int
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		sessions: make(map[string]Session),
		failures: make(map[string]int),
	}
}

func (s *MemoryStore) Create(ctx context.Context, session Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sessions[session.ID]; ok {
		return ErrInvalidSession
	}
	s.sessions[session.ID] = session
	return nil
}

func (s *MemoryStore) Get(ctx context.Context, tenantID, id string) (Session, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	session, ok := s.sessions[id]
	if !ok || session.TenantID != tenantID {
		return Session{}, ErrInvalidSession
	}
	return session, nil
}

func (s *MemoryStore) Touch(ctx context.Context, tenantID, id string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[id]
	if !ok || session.TenantID != tenantID {
		return ErrInvalidSession
	}
	session.LastSeenAt = at
	s.sessions[id] = session
	return nil
}

func (s *MemoryStore) MarkMFAVerified(ctx context.Context, tenantID, id string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[id]
	if !ok || session.TenantID != tenantID {
		return ErrInvalidSession
	}
	if session.RevokedAt != nil || session.MFAVerifiedAt != nil {
		return ErrInvalidSession
	}
	verifiedAt := at
	session.MFAVerifiedAt = &verifiedAt
	s.sessions[id] = session
	return nil
}

func (s *MemoryStore) AddMFAFailure(ctx context.Context, tenantID, id string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[id]
	if !ok || session.TenantID != tenantID || session.RevokedAt != nil {
		return 0, ErrInvalidSession
	}
	s.failures[id]++
	return s.failures[id], nil
}

func (s *MemoryStore) Revoke(ctx context.Context, tenantID, id string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[id]
	if !ok || session.TenantID != tenantID {
		return nil
	}
	if session.RevokedAt == nil {
		revokedAt := at
		session.RevokedAt = &revokedAt
		s.sessions[id] = session
	}
	return nil
}

func (s *MemoryStore) RevokeAllForUser(ctx context.Context, tenantID, userID string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, session := range s.sessions {
		if session.TenantID == tenantID && session.UserID == userID && session.RevokedAt == nil {
			revokedAt := at
			session.RevokedAt = &revokedAt
			s.sessions[id] = session
		}
	}
	return nil
}

func (s *MemoryStore) Sessions() []Session {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Session, 0, len(s.sessions))
	for _, session := range s.sessions {
		out = append(out, session)
	}
	return out
}
