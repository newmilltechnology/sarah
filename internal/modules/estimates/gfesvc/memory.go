package gfesvc

import (
	"context"
	"sort"
	"sync"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/modules/estimates"
)

// MemoryStore is a Store in memory, for tests and the window's demo mode.
// Each write enqueues its audit events on the outbox.
type MemoryStore struct {
	mu     sync.Mutex
	outbox *audit.MemoryOutbox
	gfes   map[string]estimates.GFE // by tenant|id
	pages  map[string][]byte
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore(outbox *audit.MemoryOutbox) *MemoryStore {
	return &MemoryStore{outbox: outbox, gfes: map[string]estimates.GFE{}, pages: map[string][]byte{}}
}

func key(tenantID, id string) string { return tenantID + "|" + id }

func clone(g estimates.GFE) estimates.GFE {
	g.Diagnoses = append([]string(nil), g.Diagnoses...)
	lines := make([]estimates.GFELine, len(g.Lines))
	for i, l := range g.Lines {
		l.Line.Modifiers = append([]string(nil), l.Line.Modifiers...)
		l.Line.DiagPointers = append([]int(nil), l.Line.DiagPointers...)
		lines[i] = l
	}
	g.Lines = lines
	return g
}

// SaveIssued implements Store.
func (s *MemoryStore) SaveIssued(ctx context.Context, g estimates.GFE, page []byte, events []audit.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.gfes[key(g.TenantID, g.ID)]; ok {
		return ErrNotSupersedable
	}
	if g.SupersedesID != "" {
		old, ok := s.gfes[key(g.TenantID, g.SupersedesID)]
		if !ok || old.Status != estimates.Issued || old.ClientRef != g.ClientRef {
			return ErrNotSupersedable
		}
		old.Status = estimates.Superseded
		s.gfes[key(g.TenantID, old.ID)] = old
	}
	s.gfes[key(g.TenantID, g.ID)] = clone(g)
	s.pages[key(g.TenantID, g.ID)] = append([]byte(nil), page...)
	for _, e := range events {
		s.outbox.Enqueue(e, "")
	}
	return nil
}

// Get implements Store.
func (s *MemoryStore) Get(ctx context.Context, tenantID, id string) (estimates.GFE, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.gfes[key(tenantID, id)]
	if !ok {
		return estimates.GFE{}, ErrNotFound
	}
	return clone(g), nil
}

// ListForClient implements Store.
func (s *MemoryStore) ListForClient(ctx context.Context, tenantID, clientRef string) ([]estimates.GFE, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []estimates.GFE
	for _, g := range s.gfes {
		if g.TenantID == tenantID && g.ClientRef == clientRef {
			out = append(out, clone(g))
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
func (s *MemoryStore) Page(ctx context.Context, tenantID, id string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pages[key(tenantID, id)]
	if !ok {
		return nil, ErrNotFound
	}
	return append([]byte(nil), p...), nil
}
