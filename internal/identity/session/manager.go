package session

import (
	"time"
)

const (
	DefaultIdleTimeout      = 15 * time.Minute
	DefaultAbsoluteLifetime = 12 * time.Hour
)

type Manager struct {
	Store            Store
	Clock            func() time.Time
	IdleTimeout      time.Duration
	AbsoluteLifetime time.Duration
}

func NewManager(store Store, clock func() time.Time) *Manager {
	return &Manager{
		Store:            store,
		Clock:            clock,
		IdleTimeout:      DefaultIdleTimeout,
		AbsoluteLifetime: DefaultAbsoluteLifetime,
	}
}

func (m *Manager) Start(tenantID, userID string) (string, error) {
	token, err := NewToken()
	if err != nil {
		return "", err
	}
	now := m.now()
	err = m.Store.Create(Session{
		ID:         HashToken(token),
		TenantID:   tenantID,
		UserID:     userID,
		CreatedAt:  now,
		LastSeenAt: now,
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

func (m *Manager) Check(token string) (Session, error) {
	now := m.now()
	idle, lifetime := m.limits()
	s, err := m.Store.Get(HashToken(token))
	if err != nil {
		return Session{}, ErrInvalidSession
	}
	if s.RevokedAt != nil {
		return Session{}, ErrInvalidSession
	}
	if now.Sub(s.LastSeenAt) > idle {
		return Session{}, ErrInvalidSession
	}
	if now.Sub(s.CreatedAt) > lifetime {
		return Session{}, ErrInvalidSession
	}
	if err := m.Store.Touch(s.ID, now); err != nil {
		return Session{}, ErrInvalidSession
	}
	s.LastSeenAt = now
	return s, nil
}

func (m *Manager) Logout(token string) error {
	return m.Store.Revoke(HashToken(token), m.now())
}

func (m *Manager) RevokeUser(tenantID, userID string) error {
	return m.Store.RevokeAllForUser(tenantID, userID, m.now())
}

func (m *Manager) now() time.Time {
	if m.Clock == nil {
		return time.Now()
	}
	return m.Clock()
}

func (m *Manager) limits() (time.Duration, time.Duration) {
	idle, lifetime := m.IdleTimeout, m.AbsoluteLifetime
	if idle <= 0 {
		idle = DefaultIdleTimeout
	}
	if lifetime <= 0 {
		lifetime = DefaultAbsoluteLifetime
	}
	return idle, lifetime
}
