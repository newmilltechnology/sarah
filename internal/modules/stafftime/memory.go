package stafftime

import (
	"context"
	"sort"
	"sync"
	"time"

	"newmill-platform/internal/audit"
)

// MemoryStore is a Store in memory, for tests and the HTTP layer's tests.
// Events holds every audit event a write saved.
type MemoryStore struct {
	mu      sync.Mutex
	punches map[string]Punch
	edits   []Edit
	sheets  map[string]SheetRow
	people  map[string]map[string]string
	exports map[string]Export
	Events  []audit.Event
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{punches: map[string]Punch{}, sheets: map[string]SheetRow{},
		people: map[string]map[string]string{}, exports: map[string]Export{}}
}

func sheetKey(t, u, p string) string { return t + "/" + u + "/" + p }

func (m *MemoryStore) OpenPunch(_ context.Context, tenantID, userID string) (*Punch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.punches {
		if p.TenantID == tenantID && p.UserID == userID && p.Out == nil {
			c := p
			return &c, nil
		}
	}
	return nil, nil
}

func (m *MemoryStore) GetPunch(_ context.Context, tenantID, id string) (Punch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.punches[id]
	if !ok || p.TenantID != tenantID {
		return Punch{}, ErrNotFound
	}
	return p, nil
}

func (m *MemoryStore) Punches(_ context.Context, tenantID, userID string, from, to time.Time) ([]Punch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Punch{}
	for _, p := range m.punches {
		if p.TenantID == tenantID && (userID == "" || p.UserID == userID) && !p.In.Before(from) && p.In.Before(to) {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].In.Before(out[j].In) })
	return out, nil
}

func (m *MemoryStore) InsertPunch(_ context.Context, p Punch, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.Out == nil {
		for _, q := range m.punches {
			if q.TenantID == p.TenantID && q.UserID == p.UserID && q.Out == nil {
				return ErrConflict
			}
		}
	}
	m.punches[p.ID] = p
	m.Events = append(m.Events, e)
	return nil
}

func (m *MemoryStore) ClosePunch(_ context.Context, tenantID, id string, out time.Time, note string, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.punches[id]
	if !ok || p.TenantID != tenantID {
		return ErrNotFound
	}
	if p.Out != nil {
		return ErrConflict
	}
	p.Out = &out
	if note != "" {
		p.Note = note
	}
	m.punches[id] = p
	m.Events = append(m.Events, e)
	return nil
}

func (m *MemoryStore) EditPunch(_ context.Context, ed Edit, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.punches[ed.PunchID]
	if !ok || p.TenantID != ed.TenantID {
		return ErrNotFound
	}
	out := ed.NewOut
	p.In, p.Out, p.Edited = ed.NewIn, &out, true
	m.punches[p.ID] = p
	m.edits = append(m.edits, ed)
	m.Events = append(m.Events, e)
	return nil
}

// Edits returns every saved edit, for tests.
func (m *MemoryStore) Edits() []Edit {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Edit(nil), m.edits...)
}

func (m *MemoryStore) Sheet(_ context.Context, tenantID, userID, periodStart string) (SheetRow, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.sheets[sheetKey(tenantID, userID, periodStart)]
	return r, ok, nil
}

func (m *MemoryStore) Sheets(_ context.Context, tenantID, periodStart string) ([]SheetRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []SheetRow{}
	for _, r := range m.sheets {
		if r.TenantID == tenantID && r.PeriodStart == periodStart {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *MemoryStore) PutSheet(_ context.Context, r SheetRow, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sheets[sheetKey(r.TenantID, r.UserID, r.PeriodStart)] = r
	m.Events = append(m.Events, e)
	return nil
}

func (m *MemoryStore) People(_ context.Context, tenantID string) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]string{}
	for k, v := range m.people[tenantID] {
		out[k] = v
	}
	return out, nil
}

func (m *MemoryStore) PutPerson(_ context.Context, tenantID, userID, ref string, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.people[tenantID] == nil {
		m.people[tenantID] = map[string]string{}
	}
	if ref == "" {
		delete(m.people[tenantID], userID)
	} else {
		m.people[tenantID][userID] = ref
	}
	m.Events = append(m.Events, e)
	return nil
}

func (m *MemoryStore) InsertExport(_ context.Context, x Export, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.exports[x.ID] = x
	m.Events = append(m.Events, e)
	return nil
}

func (m *MemoryStore) GetExport(_ context.Context, tenantID, id string) (Export, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	x, ok := m.exports[id]
	if !ok || x.TenantID != tenantID {
		return Export{}, ErrNotFound
	}
	return x, nil
}
