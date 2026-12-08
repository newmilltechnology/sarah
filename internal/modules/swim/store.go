package swim

import (
	"context"
	"sort"
	"strings"
	"sync"

	"newmill-platform/internal/audit"
)

// Store keeps one business's programme, its swimmers, their marks and
// their moves. Every write saves its audit event in the same transaction.
// Nothing is deleted.
type Store interface {
	// Programme is the business's programme; false when none is saved.
	Programme(ctx context.Context, tenantID string) (Programme, bool, error)
	// SaveProgramme writes p when the stored version is p.Version-1 (none
	// stored is version 0), else ErrConflict. Levels and skills are kept
	// by id; one left out of p stays stored, inactive.
	SaveProgramme(ctx context.Context, tenantID string, p Programme, e audit.Event) error

	// Swimmer is ErrNotFound when the customer is not a swimmer.
	Swimmer(ctx context.Context, tenantID, customerID string) (Swimmer, error)
	// SaveSwimmer writes s when the stored version is s.Version-1, else
	// ErrConflict; with move not nil, the move in the same transaction.
	SaveSwimmer(ctx context.Context, tenantID string, s Swimmer, move *Move, e audit.Event) error
	// Swimmers are every swimmer of the business, by customer id.
	Swimmers(ctx context.Context, tenantID string) ([]Swimmer, error)
	// ByGuardian are the swimmers a customer acts for.
	ByGuardian(ctx context.Context, tenantID, guardianID string) ([]Swimmer, error)

	AddMark(ctx context.Context, tenantID string, m Mark, e audit.Event) error
	// Marks are a swimmer's marks, oldest first.
	Marks(ctx context.Context, tenantID, customerID string) ([]Mark, error)
	// Moves are a swimmer's moves, oldest first.
	Moves(ctx context.Context, tenantID, customerID string) ([]Move, error)
}

// MemoryStore is a Store in memory, for tests. Events holds every audit
// event a write saved.
type MemoryStore struct {
	mu       sync.Mutex
	progs    map[string]Programme
	swimmers map[string]Swimmer // tenant/customer
	marks    map[string][]Mark
	moves    map[string][]Move
	Events   []audit.Event
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{progs: map[string]Programme{}, swimmers: map[string]Swimmer{}, marks: map[string][]Mark{},
		moves: map[string][]Move{}}
}

func key(tenantID, customerID string) string { return tenantID + "/" + customerID }

func cloneProgramme(p Programme) Programme {
	out := p
	out.Levels = make([]Level, len(p.Levels))
	for i, l := range p.Levels {
		l.Skills = append([]Skill{}, l.Skills...)
		out.Levels[i] = l
	}
	return out
}

func cloneSwimmer(s Swimmer) Swimmer {
	s.Guardians = append([]string{}, s.Guardians...)
	return s
}

// Programme implements Store.
func (m *MemoryStore) Programme(_ context.Context, tenantID string) (Programme, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.progs[tenantID]
	return cloneProgramme(p), ok, nil
}

// SaveProgramme implements Store, keeping left-out levels and skills
// inactive, as the PostgreSQL store does.
func (m *MemoryStore) SaveProgramme(_ context.Context, tenantID string, p Programme, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.progs[tenantID]
	if old.Version != p.Version-1 {
		return ErrConflict
	}
	m.progs[tenantID] = cloneProgramme(KeepRetired(old, p))
	m.Events = append(m.Events, e)
	return nil
}

// KeepRetired returns next with every level and skill of prev that next
// leaves out added back, inactive: retired levels after the active ones,
// retired skills after a level's own. A skill keeps the level it was
// first saved under.
func KeepRetired(prev, next Programme) Programme {
	out := cloneProgramme(next)
	levelAt := map[string]int{}
	skillSeen := map[string]bool{}
	for i, l := range out.Levels {
		levelAt[l.ID] = i
		for _, s := range l.Skills {
			skillSeen[s.ID] = true
		}
	}
	for _, l := range prev.Levels {
		i, ok := levelAt[l.ID]
		if !ok {
			r := Level{ID: l.ID, Name: l.Name, Ratio: l.Ratio, Active: false}
			out.Levels = append(out.Levels, r)
			i = len(out.Levels) - 1
			levelAt[l.ID] = i
		}
		for _, s := range l.Skills {
			if !skillSeen[s.ID] {
				skillSeen[s.ID] = true
				out.Levels[i].Skills = append(out.Levels[i].Skills, Skill{ID: s.ID, Name: s.Name, Active: false})
			}
		}
	}
	for i := range out.Levels {
		if out.Levels[i].Skills == nil {
			out.Levels[i].Skills = []Skill{}
		}
	}
	return out
}

// Swimmer implements Store.
func (m *MemoryStore) Swimmer(_ context.Context, tenantID, customerID string) (Swimmer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.swimmers[key(tenantID, customerID)]
	if !ok {
		return Swimmer{}, ErrNotFound
	}
	return cloneSwimmer(s), nil
}

// SaveSwimmer implements Store.
func (m *MemoryStore) SaveSwimmer(_ context.Context, tenantID string, s Swimmer, move *Move, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := key(tenantID, s.CustomerID)
	if m.swimmers[k].Version != s.Version-1 {
		return ErrConflict
	}
	m.swimmers[k] = cloneSwimmer(s)
	if move != nil {
		m.moves[k] = append(m.moves[k], *move)
	}
	m.Events = append(m.Events, e)
	return nil
}

// ByGuardian implements Store.
func (m *MemoryStore) ByGuardian(_ context.Context, tenantID, guardianID string) ([]Swimmer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Swimmer{}
	for k, s := range m.swimmers {
		if !strings.HasPrefix(k, tenantID+"/") {
			continue
		}
		for _, g := range s.Guardians {
			if g == guardianID {
				out = append(out, cloneSwimmer(s))
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CustomerID < out[j].CustomerID })
	return out, nil
}

// AddMark implements Store.
func (m *MemoryStore) AddMark(_ context.Context, tenantID string, mk Mark, e audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := key(tenantID, mk.CustomerID)
	m.marks[k] = append(m.marks[k], mk)
	m.Events = append(m.Events, e)
	return nil
}

// Marks implements Store.
func (m *MemoryStore) Marks(_ context.Context, tenantID, customerID string) ([]Mark, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Mark{}, m.marks[key(tenantID, customerID)]...), nil
}

// Moves implements Store.
func (m *MemoryStore) Moves(_ context.Context, tenantID, customerID string) ([]Move, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Move{}, m.moves[key(tenantID, customerID)]...), nil
}

// Swimmers implements Store.
func (m *MemoryStore) Swimmers(_ context.Context, tenantID string) ([]Swimmer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Swimmer{}
	for k, s := range m.swimmers {
		if strings.HasPrefix(k, tenantID+"/") {
			out = append(out, cloneSwimmer(s))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CustomerID < out[j].CustomerID })
	return out, nil
}
