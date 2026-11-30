package construction

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"newmill-platform/internal/audit"
)

// MemoryStore is a Store in memory, for tests and the HTTP layer's tests.
// Events holds every audit event a write saved.
type MemoryStore struct {
	mu      sync.Mutex
	sites   map[string]SiteRow
	logs    map[string]LogRow
	revs    []RevisionRow
	checks  map[string]CheckRow
	hazards map[string]HazardRow
	notes   map[string]NoteRow
	Events  []audit.Event
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{sites: map[string]SiteRow{}, logs: map[string]LogRow{}, checks: map[string]CheckRow{},
		hazards: map[string]HazardRow{}, notes: map[string]NoteRow{}}
}

func cloneBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	return append([]byte(nil), b...)
}

func cloneSite(r SiteRow) SiteRow {
	r.Sealed = cloneBytes(r.Sealed)
	r.Leads = append([]Lead(nil), r.Leads...)
	return r
}

func cloneLog(r LogRow) LogRow {
	r.Sealed = cloneBytes(r.Sealed)
	r.Weather = append([]string(nil), r.Weather...)
	return r
}

func (m *MemoryStore) nameTaken(tenantID, name, except string) bool {
	for _, s := range m.sites {
		if s.TenantID == tenantID && s.ID != except && strings.EqualFold(s.Name, name) {
			return true
		}
	}
	return false
}

func (m *MemoryStore) InsertSite(_ context.Context, r SiteRow, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.nameTaken(r.TenantID, r.Name, "") {
		return ErrConflict
	}
	m.sites[r.ID] = cloneSite(r)
	m.Events = append(m.Events, e)
	return nil
}

func (m *MemoryStore) UpdateSite(_ context.Context, r SiteRow, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.sites[r.ID]
	if !ok || old.TenantID != r.TenantID {
		return ErrNotFound
	}
	if m.nameTaken(r.TenantID, r.Name, r.ID) {
		return ErrConflict
	}
	r.CreatedBy, r.CreatedAt = old.CreatedBy, old.CreatedAt
	m.sites[r.ID] = cloneSite(r)
	m.Events = append(m.Events, e)
	return nil
}

func (m *MemoryStore) GetSite(_ context.Context, tenantID, id string) (SiteRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.sites[id]
	if !ok || r.TenantID != tenantID {
		return SiteRow{}, ErrNotFound
	}
	return cloneSite(r), nil
}

func (m *MemoryStore) Sites(_ context.Context, tenantID string) ([]SiteRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []SiteRow{}
	for _, r := range m.sites {
		if r.TenantID == tenantID {
			out = append(out, cloneSite(r))
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

func (m *MemoryStore) InsertLog(_ context.Context, r LogRow, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, l := range m.logs {
		if l.TenantID == r.TenantID && l.SiteID == r.SiteID && l.Date == r.Date && l.AuthorID == r.AuthorID {
			return ErrConflict
		}
	}
	m.logs[r.ID] = cloneLog(r)
	m.Events = append(m.Events, e)
	return nil
}

func (m *MemoryStore) UpdateLog(_ context.Context, r LogRow, rev *RevisionRow, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.logs[r.ID]
	if !ok || old.TenantID != r.TenantID {
		return ErrNotFound
	}
	if old.Version != r.Version-1 {
		return ErrConflict
	}
	if rev != nil {
		c := *rev
		c.Sealed, c.Weather = cloneBytes(c.Sealed), append([]string(nil), c.Weather...)
		m.revs = append(m.revs, c)
	}
	r.SiteID, r.Date, r.AuthorID, r.CreatedAt = old.SiteID, old.Date, old.AuthorID, old.CreatedAt
	m.logs[r.ID] = cloneLog(r)
	m.Events = append(m.Events, e)
	return nil
}

func (m *MemoryStore) GetLog(_ context.Context, tenantID, id string) (LogRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.logs[id]
	if !ok || r.TenantID != tenantID {
		return LogRow{}, ErrNotFound
	}
	return cloneLog(r), nil
}

func (m *MemoryStore) Logs(_ context.Context, tenantID string, f LogFilter) ([]LogRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []LogRow{}
	for _, r := range m.logs {
		if r.TenantID != tenantID || (f.SiteID != "" && r.SiteID != f.SiteID) || (f.AuthorID != "" && r.AuthorID != f.AuthorID) ||
			(f.Status != "" && r.Status != f.Status) || (f.From != "" && r.Date < f.From) || (f.To != "" && r.Date > f.To) {
			continue
		}
		out = append(out, cloneLog(r))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			return out[i].Date > out[j].Date
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

func (m *MemoryStore) Revisions(_ context.Context, tenantID, logID string) ([]RevisionRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []RevisionRow{}
	for _, r := range m.revs {
		if r.TenantID == tenantID && r.LogID == logID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *MemoryStore) InsertCheck(_ context.Context, r CheckRow, hz []HazardRow, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r.Sealed = cloneBytes(r.Sealed)
	m.checks[r.ID] = r
	for _, h := range hz {
		h.Sealed = cloneBytes(h.Sealed)
		m.hazards[h.ID] = h
	}
	m.Events = append(m.Events, e)
	return nil
}

func (m *MemoryStore) checkHazards(tenantID, checkID string) []HazardRow {
	out := []HazardRow{}
	for _, h := range m.hazards {
		if h.TenantID == tenantID && h.CheckID == checkID {
			out = append(out, h)
		}
	}
	sortHazards(out)
	return out
}

func sortHazards(hz []HazardRow) {
	sort.Slice(hz, func(i, j int) bool {
		if !hz[i].CreatedAt.Equal(hz[j].CreatedAt) {
			return hz[i].CreatedAt.Before(hz[j].CreatedAt)
		}
		if hz[i].CheckID != hz[j].CheckID {
			return hz[i].CheckID < hz[j].CheckID
		}
		return hz[i].Position < hz[j].Position
	})
}

func (m *MemoryStore) GetCheck(_ context.Context, tenantID, id string) (CheckRow, []HazardRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.checks[id]
	if !ok || r.TenantID != tenantID {
		return CheckRow{}, nil, ErrNotFound
	}
	return r, m.checkHazards(tenantID, id), nil
}

func (m *MemoryStore) Checks(_ context.Context, tenantID, siteID, from, to string, limit int) ([]CheckRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []CheckRow{}
	for _, r := range m.checks {
		if r.TenantID != tenantID || (siteID != "" && r.SiteID != siteID) || (from != "" && r.Date < from) || (to != "" && r.Date > to) {
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			return out[i].Date > out[j].Date
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemoryStore) GetHazard(_ context.Context, tenantID, id string) (HazardRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.hazards[id]
	if !ok || h.TenantID != tenantID {
		return HazardRow{}, ErrNotFound
	}
	return h, nil
}

func (m *MemoryStore) PresentHazards(_ context.Context, tenantID, siteID string) ([]HazardRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []HazardRow{}
	for _, h := range m.hazards {
		if h.TenantID == tenantID && h.Status == HazardPresent && (siteID == "" || h.SiteID == siteID) {
			out = append(out, h)
		}
	}
	sortHazards(out)
	return out, nil
}

func (m *MemoryStore) ClearHazard(_ context.Context, tenantID, id, by string, at time.Time, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.hazards[id]
	if !ok || h.TenantID != tenantID {
		return ErrNotFound
	}
	if h.Status != HazardPresent {
		return ErrConflict
	}
	h.Status, h.ClearedBy, h.ClearedAt = HazardCleared, by, &at
	m.hazards[id] = h
	m.Events = append(m.Events, e)
	return nil
}

func (m *MemoryStore) InsertNote(_ context.Context, r NoteRow, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r.Sealed = cloneBytes(r.Sealed)
	m.notes[r.ID] = r
	m.Events = append(m.Events, e)
	return nil
}

func (m *MemoryStore) GetNote(_ context.Context, tenantID, id string) (NoteRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.notes[id]
	if !ok || r.TenantID != tenantID {
		return NoteRow{}, ErrNotFound
	}
	return r, nil
}

func (m *MemoryStore) ActiveNotes(_ context.Context, tenantID, siteID string) ([]NoteRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []NoteRow{}
	for _, r := range m.notes {
		if r.TenantID == tenantID && r.RemovedAt == nil && (siteID == "" || r.SiteID == siteID || r.SiteID == "") {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].PostedAt.Equal(out[j].PostedAt) {
			return out[i].PostedAt.After(out[j].PostedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (m *MemoryStore) RemoveNote(_ context.Context, tenantID, id, by string, at time.Time, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.notes[id]
	if !ok || r.TenantID != tenantID {
		return ErrNotFound
	}
	if r.RemovedAt != nil {
		return ErrConflict
	}
	r.RemovedBy, r.RemovedAt = by, &at
	m.notes[id] = r
	m.Events = append(m.Events, e)
	return nil
}
