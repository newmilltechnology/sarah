package classes

import (
	"context"
	"sort"
	"sync"
	"time"

	"newmill-platform/internal/audit"
)

// Store keeps classes, sessions and seats. Every write saves its audit
// event in the same transaction. Nothing is deleted.
type Store interface {
	InsertClass(ctx context.Context, c Class, e audit.Event) error
	// UpdateClass saves c when the stored version is c.Version-1, else
	// ErrConflict.
	UpdateClass(ctx context.Context, c Class, e audit.Event) error
	Class(ctx context.Context, tenantID, id string) (Class, error)
	// Classes is every class, by title.
	Classes(ctx context.Context, tenantID string) ([]Class, error)
	// InsertSessions adds sessions of one class.
	InsertSessions(ctx context.Context, tenantID string, list []Session, e audit.Event) error
	// UpdateSession saves s when the stored version is s.Version-1, else
	// ErrConflict.
	UpdateSession(ctx context.Context, s Session, e audit.Event) error
	// Session is one session, with its counts.
	Session(ctx context.Context, tenantID, id string) (Session, error)
	// Sessions are the sessions starting in [from, to), by start, with
	// their counts.
	Sessions(ctx context.Context, tenantID string, from, to time.Time) ([]Session, error)
	// ClassSessions are a class's scheduled sessions starting at or after
	// from, by start.
	ClassSessions(ctx context.Context, tenantID, classID string, from time.Time) ([]Session, error)
	// Book adds a seat under the session's lock: booked while fewer than
	// cap seats are taken, else on the waitlist. A session that is not
	// scheduled, or an attendee who already holds a seat in it, is
	// ErrConflict. It returns the seat as saved.
	Book(ctx context.Context, s Seat, cap int, e audit.Event) (Seat, error)
	// UpdateSeat saves s when the stored version is s.Version-1, else
	// ErrConflict.
	UpdateSeat(ctx context.Context, s Seat, e audit.Event) error
	// CancelSeat saves s (cancelled) as UpdateSeat does, then, under the
	// session's lock, books the waitlist in order while fewer than cap
	// seats are taken. It returns the seats it booked.
	CancelSeat(ctx context.Context, s Seat, cap int, at time.Time, e audit.Event) ([]Seat, error)
	// Fill books the waitlist in order while fewer than cap seats are
	// taken, and returns the seats it booked.
	Fill(ctx context.Context, tenantID, sessionID string, cap int, at time.Time, e audit.Event) ([]Seat, error)
	Seat(ctx context.Context, tenantID, id string) (Seat, error)
	// Roster is a session's seats: taken seats by booking time, then the
	// waitlist in order, then cancelled ones.
	Roster(ctx context.Context, tenantID, sessionID string) ([]Seat, error)
	// AttendeeSeats are the seats of the attendees in sessions starting
	// in [from, to).
	AttendeeSeats(ctx context.Context, tenantID string, attendees []string, from, to time.Time) ([]Seat, error)
}

// MemoryStore is a Store in memory, for tests.
type MemoryStore struct {
	mu       sync.Mutex
	classes  map[string]Class
	sessions map[string]Session
	seats    map[string]Seat
	Events   []audit.Event
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{classes: map[string]Class{}, sessions: map[string]Session{}, seats: map[string]Seat{}}
}

// InsertClass implements Store.
func (m *MemoryStore) InsertClass(_ context.Context, c Class, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.classes[c.ID]; ok {
		return ErrConflict
	}
	c.StaffIDs = append([]string{}, c.StaffIDs...)
	m.classes[c.ID] = c
	m.Events = append(m.Events, e)
	return nil
}

// UpdateClass implements Store.
func (m *MemoryStore) UpdateClass(_ context.Context, c Class, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.classes[c.ID]
	if !ok || old.TenantID != c.TenantID || old.Version != c.Version-1 {
		return ErrConflict
	}
	c.StaffIDs = append([]string{}, c.StaffIDs...)
	m.classes[c.ID] = c
	m.Events = append(m.Events, e)
	return nil
}

// Class implements Store.
func (m *MemoryStore) Class(_ context.Context, tenantID, id string) (Class, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.classes[id]
	if !ok || c.TenantID != tenantID {
		return Class{}, ErrNotFound
	}
	c.StaffIDs = append([]string{}, c.StaffIDs...)
	return c, nil
}

// Classes implements Store.
func (m *MemoryStore) Classes(_ context.Context, tenantID string) ([]Class, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Class{}
	for _, c := range m.classes {
		if c.TenantID == tenantID {
			c.StaffIDs = append([]string{}, c.StaffIDs...)
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Title < out[j].Title || (out[i].Title == out[j].Title && out[i].ID < out[j].ID)
	})
	return out, nil
}

// InsertSessions implements Store.
func (m *MemoryStore) InsertSessions(_ context.Context, tenantID string, list []Session, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range list {
		if _, ok := m.sessions[s.ID]; ok || s.TenantID != tenantID {
			return ErrConflict
		}
		if c, ok := m.classes[s.ClassID]; !ok || c.TenantID != tenantID {
			return ErrNotFound
		}
	}
	for _, s := range list {
		m.sessions[s.ID] = s
	}
	m.Events = append(m.Events, e)
	return nil
}

// UpdateSession implements Store.
func (m *MemoryStore) UpdateSession(_ context.Context, s Session, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.sessions[s.ID]
	if !ok || old.TenantID != s.TenantID || old.Version != s.Version-1 {
		return ErrConflict
	}
	s.Booked, s.Waiting = 0, 0
	m.sessions[s.ID] = s
	m.Events = append(m.Events, e)
	return nil
}

func (m *MemoryStore) counted(s Session) Session {
	s.Booked, s.Waiting = 0, 0
	for _, st := range m.seats {
		if st.TenantID != s.TenantID || st.SessionID != s.ID {
			continue
		}
		if st.Taken() {
			s.Booked++
		} else if st.Status == SeatWaiting {
			s.Waiting++
		}
	}
	return s
}

// Session implements Store.
func (m *MemoryStore) Session(_ context.Context, tenantID, id string) (Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok || s.TenantID != tenantID {
		return Session{}, ErrNotFound
	}
	return m.counted(s), nil
}

func sortSessions(out []Session) {
	sort.Slice(out, func(i, j int) bool {
		return out[i].StartsAt.Before(out[j].StartsAt) || (out[i].StartsAt.Equal(out[j].StartsAt) && out[i].ID < out[j].ID)
	})
}

// Sessions implements Store.
func (m *MemoryStore) Sessions(_ context.Context, tenantID string, from, to time.Time) ([]Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Session{}
	for _, s := range m.sessions {
		if s.TenantID == tenantID && !s.StartsAt.Before(from) && s.StartsAt.Before(to) {
			out = append(out, m.counted(s))
		}
	}
	sortSessions(out)
	return out, nil
}

// ClassSessions implements Store.
func (m *MemoryStore) ClassSessions(_ context.Context, tenantID, classID string, from time.Time) ([]Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Session{}
	for _, s := range m.sessions {
		if s.TenantID == tenantID && s.ClassID == classID && s.Status == SessionScheduled && !s.StartsAt.Before(from) {
			out = append(out, m.counted(s))
		}
	}
	sortSessions(out)
	return out, nil
}

func (m *MemoryStore) seatsOf(tenantID, sessionID string) []Seat {
	out := []Seat{}
	for _, st := range m.seats {
		if st.TenantID == tenantID && st.SessionID == sessionID {
			out = append(out, st)
		}
	}
	rank := func(s Seat) int {
		switch {
		case s.Taken():
			return 0
		case s.Status == SeatWaiting:
			return 1
		}
		return 2
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if rank(a) != rank(b) {
			return rank(a) < rank(b)
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID < b.ID
	})
	return out
}

// Book implements Store.
func (m *MemoryStore) Book(_ context.Context, st Seat, cap int, e audit.Event) (Seat, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[st.SessionID]
	if !ok || s.TenantID != st.TenantID {
		return Seat{}, ErrNotFound
	}
	if _, ok := m.seats[st.ID]; ok || s.Status != SessionScheduled {
		return Seat{}, ErrConflict
	}
	taken := 0
	for _, o := range m.seatsOf(st.TenantID, st.SessionID) {
		if o.AttendeeRef == st.AttendeeRef && o.Holds() {
			return Seat{}, ErrConflict
		}
		if o.Taken() {
			taken++
		}
	}
	st.Status = SeatWaiting
	if taken < cap {
		st.Status = SeatBooked
	}
	m.seats[st.ID] = st
	m.Events = append(m.Events, e)
	return st, nil
}

// UpdateSeat implements Store.
func (m *MemoryStore) UpdateSeat(_ context.Context, st Seat, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.updateSeat(st); err != nil {
		return err
	}
	m.Events = append(m.Events, e)
	return nil
}

func (m *MemoryStore) updateSeat(st Seat) error {
	old, ok := m.seats[st.ID]
	if !ok || old.TenantID != st.TenantID || old.Version != st.Version-1 {
		return ErrConflict
	}
	m.seats[st.ID] = st
	return nil
}

func (m *MemoryStore) fill(tenantID, sessionID string, cap int, at time.Time) []Seat {
	list := m.seatsOf(tenantID, sessionID)
	taken := 0
	for _, o := range list {
		if o.Taken() {
			taken++
		}
	}
	out := []Seat{}
	for _, o := range list {
		if taken >= cap {
			break
		}
		if o.Status != SeatWaiting {
			continue
		}
		o.Status, o.Version, o.UpdatedAt = SeatBooked, o.Version+1, at
		m.seats[o.ID] = o
		out = append(out, o)
		taken++
	}
	return out
}

// CancelSeat implements Store.
func (m *MemoryStore) CancelSeat(_ context.Context, st Seat, cap int, at time.Time, e audit.Event) ([]Seat, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.updateSeat(st); err != nil {
		return nil, err
	}
	m.Events = append(m.Events, e)
	return m.fill(st.TenantID, st.SessionID, cap, at), nil
}

// Fill implements Store.
func (m *MemoryStore) Fill(_ context.Context, tenantID, sessionID string, cap int, at time.Time, e audit.Event) ([]Seat, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[sessionID]; !ok || s.TenantID != tenantID {
		return nil, ErrNotFound
	}
	m.Events = append(m.Events, e)
	return m.fill(tenantID, sessionID, cap, at), nil
}

// Seat implements Store.
func (m *MemoryStore) Seat(_ context.Context, tenantID, id string) (Seat, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.seats[id]
	if !ok || st.TenantID != tenantID {
		return Seat{}, ErrNotFound
	}
	return st, nil
}

// Roster implements Store.
func (m *MemoryStore) Roster(_ context.Context, tenantID, sessionID string) ([]Seat, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seatsOf(tenantID, sessionID), nil
}

// AttendeeSeats implements Store.
func (m *MemoryStore) AttendeeSeats(_ context.Context, tenantID string, attendees []string, from, to time.Time) ([]Seat, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	want := map[string]bool{}
	for _, a := range attendees {
		want[a] = true
	}
	out := []Seat{}
	for _, st := range m.seats {
		s := m.sessions[st.SessionID]
		if st.TenantID == tenantID && want[st.AttendeeRef] && !s.StartsAt.Before(from) && s.StartsAt.Before(to) {
			out = append(out, st)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := m.sessions[out[i].SessionID], m.sessions[out[j].SessionID]
		if !a.StartsAt.Equal(b.StartsAt) {
			return a.StartsAt.Before(b.StartsAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}
