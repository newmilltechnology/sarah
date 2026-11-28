package customerweb

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Code is a sign-in code as stored: only its HMAC.
type Code struct {
	ID, TenantID, CustomerID, HMAC string
	CreatedAt, ExpiresAt           time.Time
	Attempts                       int
	Synthetic                      bool
}

// Session is a customer's session as stored: only the token's SHA-256.
type Session struct {
	ID, TenantID, CustomerID, TokenSHA256 string
	CreatedAt, LastSeenAt                 time.Time
	Synthetic                             bool
}

// ErrNotFound is a Store's "no such row".
var ErrNotFound = errors.New("customerweb: not found")

// Store keeps codes and sessions, scoped to tenantID on every call.
type Store interface {
	// PutCode stores c and closes any other unused code of the customer.
	PutCode(ctx context.Context, c Code) error
	// LiveCode is the customer's newest unused, unexpired code.
	LiveCode(ctx context.Context, tenantID, customerID string, now time.Time) (Code, error)
	// Attempt counts one try at a code and returns the new count.
	Attempt(ctx context.Context, tenantID, codeID string) (int, error)
	// UseCode closes a code.
	UseCode(ctx context.Context, tenantID, codeID string, at time.Time) error
	// CodesSince counts the customer's codes made at or after since.
	CodesSince(ctx context.Context, tenantID, customerID string, since time.Time) (int, error)

	StartSession(ctx context.Context, s Session) error
	// Session is the live (not ended) session with this token hash.
	Session(ctx context.Context, tenantID, tokenSHA256 string) (Session, error)
	TouchSession(ctx context.Context, tenantID, id string, at time.Time) error
	EndSession(ctx context.Context, tenantID, id string, at time.Time) error
}

// MemoryStore is a Store in memory, for tests.
type MemoryStore struct {
	mu       sync.Mutex
	codes    map[string]*memCode
	sessions map[string]*memSession
}

type memCode struct {
	Code
	used bool
}

type memSession struct {
	Session
	ended bool
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{codes: map[string]*memCode{}, sessions: map[string]*memSession{}}
}

// PutCode implements Store.
func (m *MemoryStore) PutCode(ctx context.Context, c Code) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.codes {
		if x.TenantID == c.TenantID && x.CustomerID == c.CustomerID {
			x.used = true
		}
	}
	m.codes[c.ID] = &memCode{Code: c}
	return nil
}

// LiveCode implements Store.
func (m *MemoryStore) LiveCode(ctx context.Context, tenantID, customerID string, now time.Time) (Code, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *memCode
	for _, x := range m.codes {
		if x.TenantID == tenantID && x.CustomerID == customerID && !x.used && now.Before(x.ExpiresAt) &&
			(best == nil || x.CreatedAt.After(best.CreatedAt)) {
			best = x
		}
	}
	if best == nil {
		return Code{}, ErrNotFound
	}
	return best.Code, nil
}

// Attempt implements Store.
func (m *MemoryStore) Attempt(ctx context.Context, tenantID, codeID string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	x, ok := m.codes[codeID]
	if !ok || x.TenantID != tenantID {
		return 0, ErrNotFound
	}
	x.Attempts++
	return x.Attempts, nil
}

// UseCode implements Store.
func (m *MemoryStore) UseCode(ctx context.Context, tenantID, codeID string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	x, ok := m.codes[codeID]
	if !ok || x.TenantID != tenantID || x.used {
		return ErrNotFound
	}
	x.used = true
	return nil
}

// CodesSince implements Store.
func (m *MemoryStore) CodesSince(ctx context.Context, tenantID, customerID string, since time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, x := range m.codes {
		if x.TenantID == tenantID && x.CustomerID == customerID && !x.CreatedAt.Before(since) {
			n++
		}
	}
	return n, nil
}

// StartSession implements Store.
func (m *MemoryStore) StartSession(ctx context.Context, s Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[s.ID] = &memSession{Session: s}
	return nil
}

// Session implements Store.
func (m *MemoryStore) Session(ctx context.Context, tenantID, tokenSHA256 string) (Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.sessions {
		if x.TenantID == tenantID && x.TokenSHA256 == tokenSHA256 && !x.ended {
			return x.Session, nil
		}
	}
	return Session{}, ErrNotFound
}

// TouchSession implements Store.
func (m *MemoryStore) TouchSession(ctx context.Context, tenantID, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	x, ok := m.sessions[id]
	if !ok || x.TenantID != tenantID || x.ended {
		return ErrNotFound
	}
	x.LastSeenAt = at
	return nil
}

// EndSession implements Store.
func (m *MemoryStore) EndSession(ctx context.Context, tenantID, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	x, ok := m.sessions[id]
	if !ok || x.TenantID != tenantID {
		return ErrNotFound
	}
	x.ended = true
	return nil
}
