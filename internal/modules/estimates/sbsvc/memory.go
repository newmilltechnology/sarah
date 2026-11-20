package sbsvc

import (
	"context"
	"errors"
	"sort"
	"sync"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/modules/estimates"
)

// MemoryStore is a Store in memory, for tests and the window's demo mode.
type MemoryStore struct {
	mu     sync.Mutex
	outbox *audit.MemoryOutbox
	bills  map[string]estimates.Superbill
	pages  map[string][]byte
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore whose writes enqueue their
// audit events on outbox.
func NewMemoryStore(outbox *audit.MemoryOutbox) *MemoryStore {
	return &MemoryStore{outbox: outbox, bills: map[string]estimates.Superbill{}, pages: map[string][]byte{}}
}

func key(tenantID, id string) string { return tenantID + "|" + id }

func clone(s estimates.Superbill) estimates.Superbill {
	s.Diagnoses = append([]string(nil), s.Diagnoses...)
	lines := make([]estimates.SuperbillLine, len(s.Lines))
	for i, l := range s.Lines {
		l.Line.Modifiers = append([]string(nil), l.Line.Modifiers...)
		l.Line.DiagPointers = append([]int(nil), l.Line.DiagPointers...)
		lines[i] = l
	}
	s.Lines = lines
	return s
}

// Save implements Store.
func (m *MemoryStore) Save(ctx context.Context, s estimates.Superbill, page []byte, events []audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.bills[key(s.TenantID, s.ID)]; ok {
		return errors.New("sbsvc: superbill id already used")
	}
	m.bills[key(s.TenantID, s.ID)] = clone(s)
	m.pages[key(s.TenantID, s.ID)] = append([]byte(nil), page...)
	for _, e := range events {
		m.outbox.Enqueue(e, "")
	}
	return nil
}

// Get implements Store.
func (m *MemoryStore) Get(ctx context.Context, tenantID, id string) (estimates.Superbill, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.bills[key(tenantID, id)]
	if !ok {
		return estimates.Superbill{}, ErrNotFound
	}
	return clone(s), nil
}

// ListForClient implements Store.
func (m *MemoryStore) ListForClient(ctx context.Context, tenantID, clientRef string) ([]estimates.Superbill, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []estimates.Superbill
	for _, s := range m.bills {
		if s.TenantID == tenantID && s.ClientRef == clientRef {
			out = append(out, clone(s))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		ti, tj := out[i].IssuedAt, out[j].IssuedAt
		if ti != nil && tj != nil && !ti.Equal(*tj) {
			return ti.After(*tj)
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// Page implements Store.
func (m *MemoryStore) Page(ctx context.Context, tenantID, id string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.pages[key(tenantID, id)]
	if !ok {
		return nil, ErrNotFound
	}
	return append([]byte(nil), p...), nil
}
