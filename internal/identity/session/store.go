package session

import (
	"sync"
	"time"
)

type Store interface {
	Create(session Session) error
	Get(id string) (Session, error)
	Touch(id string, at time.Time) error
	Revoke(id string, at time.Time) error
	RevokeAllForUser(tenantID, userID string, at time.Time) error
}

type MemoryStore struct {
	mu       sync.RWMutex
	sessions map[string]Session
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{sessions: make(map[string]Session)}
}

func (s *MemoryStore) Create(session Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sessions[session.ID]; ok {
		return ErrInvalidSession
	}
	s.sessions[session.ID] = session
	return nil
}

func (s *MemoryStore) Get(id string) (Session, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	session, ok := s.sessions[id]
	if !ok {
		return Session{}, ErrInvalidSession
	}
	return session, nil
}

func (s *MemoryStore) Touch(id string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[id]
	if !ok {
		return ErrInvalidSession
	}
	session.LastSeenAt = at
	s.sessions[id] = session
	return nil
}

func (s *MemoryStore) Revoke(id string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[id]
	if !ok {
		return nil
	}
	if session.RevokedAt == nil {
		at := at
		session.RevokedAt = &at
		s.sessions[id] = session
	}
	return nil
}

func (s *MemoryStore) RevokeAllForUser(tenantID, userID string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, session := range s.sessions {
		if session.TenantID == tenantID && session.UserID == userID && session.RevokedAt == nil {
			at := at
			session.RevokedAt = &at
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
