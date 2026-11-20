package session

import (
	"context"
	"time"
)

const (
	DefaultIdleTimeout      = 15 * time.Minute
	DefaultAbsoluteLifetime = 10 * time.Hour // Nicky, 2026-11-20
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

func (m *Manager) Start(ctx context.Context, tenantID, userID string) (string, error) {
	token, err := NewToken(tenantID)
	if err != nil {
		return "", err
	}
	now := m.now()
	err = m.Store.Create(ctx, Session{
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

func (m *Manager) Check(ctx context.Context, token string) (Session, error) {
	tenantID, err := ParseToken(token)
	if err != nil {
		return Session{}, ErrInvalidSession
	}
	now := m.now()
	idle, lifetime := m.limits()
	s, err := m.Store.Get(ctx, tenantID, HashToken(token))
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
	if err := m.Store.Touch(ctx, tenantID, s.ID, now); err != nil {
		return Session{}, ErrInvalidSession
	}
	s.LastSeenAt = now
	return s, nil
}

func (m *Manager) VerifyMFA(ctx context.Context, token string) error {
	tenantID, err := ParseToken(token)
	if err != nil {
		return ErrInvalidSession
	}
	now := m.now()
	idle, lifetime := m.limits()
	s, err := m.Store.Get(ctx, tenantID, HashToken(token))
	if err != nil {
		return ErrInvalidSession
	}
	if s.RevokedAt != nil {
		return ErrInvalidSession
	}
	if now.Sub(s.LastSeenAt) > idle {
		return ErrInvalidSession
	}
	if now.Sub(s.CreatedAt) > lifetime {
		return ErrInvalidSession
	}
	if err := m.Store.MarkMFAVerified(ctx, tenantID, s.ID, now); err != nil {
		return ErrInvalidSession
	}
	return nil
}

func (m *Manager) AddMFAFailure(ctx context.Context, token string) (int, error) {
	tenantID, err := ParseToken(token)
	if err != nil {
		return 0, ErrInvalidSession
	}
	return m.Store.AddMFAFailure(ctx, tenantID, HashToken(token))
}

func (m *Manager) Logout(ctx context.Context, token string) error {
	tenantID, err := ParseToken(token)
	if err != nil {
		return nil
	}
	return m.Store.Revoke(ctx, tenantID, HashToken(token), m.now())
}

func (m *Manager) RevokeUser(ctx context.Context, tenantID, userID string) error {
	return m.Store.RevokeAllForUser(ctx, tenantID, userID, m.now())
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
