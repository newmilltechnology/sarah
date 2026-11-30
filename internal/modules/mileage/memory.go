package mileage

import (
	"context"
	"sort"
	"sync"
	"time"

	"newmill-platform/internal/audit"
)

// MemoryStore is a Store in memory, for tests. Events holds every audit
// event a write saved.
type MemoryStore struct {
	mu     sync.Mutex
	trips  map[string]TripRow
	Events []audit.Event
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore { return &MemoryStore{trips: map[string]TripRow{}} }

func clone(r TripRow) TripRow {
	r.Sealed = append([]byte(nil), r.Sealed...)
	return r
}

func (m *MemoryStore) InsertTrip(_ context.Context, r TripRow, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.trips[r.ID] = clone(r)
	m.Events = append(m.Events, e)
	return nil
}

func (m *MemoryStore) UpdateTrip(_ context.Context, r TripRow, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.trips[r.ID]
	if !ok || old.TenantID != r.TenantID {
		return ErrNotFound
	}
	if old.Status != StatusSubmitted || old.Version != r.Version-1 {
		return ErrConflict
	}
	r.UserID, r.CreatedBy, r.CreatedAt = old.UserID, old.CreatedBy, old.CreatedAt
	m.trips[r.ID] = clone(r)
	m.Events = append(m.Events, e)
	return nil
}

func (m *MemoryStore) GetTrip(_ context.Context, tenantID, id string) (TripRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.trips[id]
	if !ok || r.TenantID != tenantID {
		return TripRow{}, ErrNotFound
	}
	return clone(r), nil
}

func (m *MemoryStore) Trips(_ context.Context, tenantID, userID, from, to string) ([]TripRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []TripRow{}
	for _, r := range m.trips {
		if r.TenantID == tenantID && (userID == "" || r.UserID == userID) && r.Date >= from && r.Date <= to {
			out = append(out, clone(r))
		}
	}
	sortTrips(out)
	return out, nil
}

func sortTrips(t []TripRow) {
	sort.Slice(t, func(i, j int) bool {
		if t[i].Date != t[j].Date {
			return t[i].Date < t[j].Date
		}
		if !t[i].CreatedAt.Equal(t[j].CreatedAt) {
			return t[i].CreatedAt.Before(t[j].CreatedAt)
		}
		return t[i].ID < t[j].ID
	})
}

func (m *MemoryStore) MarkPaid(_ context.Context, tenantID string, paid []Paid, by string, at time.Time, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range paid {
		r, ok := m.trips[p.TripID]
		if !ok || r.TenantID != tenantID || r.Status != StatusSubmitted {
			return ErrConflict
		}
	}
	for _, p := range paid {
		r := m.trips[p.TripID]
		a := at
		r.Status, r.PaidBy, r.PaidAt, r.PaidTenths, r.PaidRate, r.Version = StatusPaid, by, &a, p.Tenths, p.Rate, r.Version+1
		m.trips[p.TripID] = r
	}
	m.Events = append(m.Events, e)
	return nil
}
