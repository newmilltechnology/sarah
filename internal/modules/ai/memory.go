package ai

import (
	"context"
	"sync"
	"time"
)

// MemoryStore is a Store in memory, for tests and the window's demo; it
// behaves as the PostgreSQL store does (storetest checks both).
type MemoryStore struct {
	mu   sync.Mutex
	reqs map[string]RequestRow // by id
	outs map[string]OutputRow  // by request id
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{reqs: map[string]RequestRow{}, outs: map[string]OutputRow{}}
}

// Insert implements Store.
func (m *MemoryStore) Insert(_ context.Context, r RequestRow) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.reqs[r.ID]; dup || r.Status != StatusQueued {
		return ErrStoreConflict
	}
	m.reqs[r.ID] = r
	return nil
}

func (m *MemoryStore) row(tenantID, id string) (RequestRow, bool) {
	r, ok := m.reqs[id]
	if !ok || r.TenantID != tenantID {
		return RequestRow{}, false
	}
	return r, true
}

// Get implements Store.
func (m *MemoryStore) Get(_ context.Context, tenantID, id string) (RequestRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.row(tenantID, id)
	if !ok {
		return RequestRow{}, ErrStoreNotFound
	}
	return r, nil
}

// CountSince implements Store.
func (m *MemoryStore) CountSince(_ context.Context, tenantID, actorID string, since time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.reqs {
		if r.TenantID == tenantID && (actorID == "" || r.ActorID == actorID) && !r.CreatedAt.Before(since) {
			n++
		}
	}
	return n, nil
}

// CountPending implements Store.
func (m *MemoryStore) CountPending(_ context.Context, tenantID string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.reqs {
		if r.TenantID == tenantID && (r.Status == StatusQueued || r.Status == StatusRunning) {
			n++
		}
	}
	return n, nil
}

// Start implements Store.
func (m *MemoryStore) Start(_ context.Context, tenantID, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.row(tenantID, id)
	if !ok {
		return ErrStoreNotFound
	}
	if r.Status != StatusQueued {
		return ErrStoreConflict
	}
	r.Status, r.StartedAt = StatusRunning, &at
	m.reqs[id] = r
	return nil
}

// Finish implements Store.
func (m *MemoryStore) Finish(_ context.Context, tenantID, id string, f Finish) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.row(tenantID, id)
	if !ok {
		return ErrStoreNotFound
	}
	if r.Status != StatusRunning || (f.Status != StatusReady && f.Status != StatusFailed) || (f.Status == StatusReady) != (f.Output != nil) {
		return ErrStoreConflict
	}
	if f.Output != nil {
		if _, dup := m.outs[id]; dup || f.Output.TenantID != tenantID || f.Output.RequestID != id || len(f.Output.OutputEnc) < 29 {
			return ErrStoreConflict
		}
		o := *f.Output
		o.OutputEnc = append([]byte(nil), o.OutputEnc...)
		m.outs[id] = o
	}
	at := f.At
	r.Status, r.Code, r.FinishedAt = f.Status, f.Code, &at
	r.Backend, r.ModelID, r.ModelSHA256, r.OutputSHA256 = f.Backend, f.ModelID, f.ModelSHA256, f.OutputSHA256
	r.TokensIn, r.TokensOut = f.TokensIn, f.TokensOut
	m.reqs[id] = r
	return nil
}

// Output implements Store.
func (m *MemoryStore) Output(_ context.Context, tenantID, id string) (OutputRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.outs[id]
	if !ok || o.TenantID != tenantID {
		return OutputRow{}, ErrStoreNotFound
	}
	o.OutputEnc = append([]byte(nil), o.OutputEnc...)
	return o, nil
}

// Decide implements Store.
func (m *MemoryStore) Decide(_ context.Context, tenantID, id, decision string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.row(tenantID, id)
	if !ok {
		return ErrStoreNotFound
	}
	if r.Status != StatusReady {
		return ErrStoreConflict
	}
	switch decision {
	case DecisionUsed, DecisionEdited, DecisionDiscarded:
	default:
		return ErrStoreConflict
	}
	r.Status, r.Decision, r.DecidedAt = decision, decision, &at
	m.reqs[id] = r
	return nil
}

// Purge implements Store.
func (m *MemoryStore) Purge(_ context.Context, tenantID string, now, stale time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, r := range m.reqs {
		if r.TenantID != tenantID {
			continue
		}
		switch r.Status {
		case StatusReady:
			if o, ok := m.outs[id]; ok && !o.ExpiresAt.After(now) {
				r.Status = StatusExpired
				m.reqs[id] = r
			}
		case StatusQueued, StatusRunning:
			if r.CreatedAt.Before(stale) {
				at := now
				r.Status, r.Code, r.FinishedAt = StatusFailed, string(CodeTimeout), &at
				m.reqs[id] = r
			}
		}
	}
	n := 0
	for id, o := range m.outs {
		if o.TenantID != tenantID || len(o.OutputEnc) == 0 {
			continue
		}
		r := m.reqs[id]
		if !o.ExpiresAt.After(now) || r.DecidedAt != nil {
			o.OutputEnc = []byte{}
			m.outs[id] = o
			n++
		}
	}
	return n, nil
}
