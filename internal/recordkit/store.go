package recordkit

import (
	"context"
	"sort"
	"sync"

	"newmill-platform/internal/audit"
)

// MaxList is the most records one list reads from the store.
const MaxList = 5000

// Query picks records of one kind: under a parent, pointing at a record of
// another module, or all of them. Empty fields do not filter.
type Query struct {
	Kind     string
	ParentID string
	RefType  string
	RefID    string
	// All reads every record the query picks, past MaxList: for a view
	// or a rule, which must see the whole set, never for a page.
	All bool
}

// Guard is a check run under the store's lock on a scope: every record of
// Kind under ParentID, or of Kind in the business when All. The store reads
// the scope's rows inside the write's transaction, after taking the lock,
// and saves nothing when Check refuses.
type Guard struct {
	Kind     string
	ParentID string
	All      bool
	// ID and Children, on a change to a record whose kind has child
	// kinds: the store also takes each child scope's lock (the lock a
	// child's own write takes), after the record's own, and reads the
	// record's children, every one.
	ID       string
	Children []ChildScope
	Check    func(Scope) error
}

// Scope is what a guard's check sees, every part read inside the write's
// transaction after the guard's locks are taken.
type Scope struct {
	// Siblings is every record of the guarded scope.
	Siblings []Row
	// Children is every record of the Guard's child kinds under Guard.ID.
	Children []Row
	// Parent is the record's parent as it stands under the lock: a
	// change to the parent that its children's rules depend on takes the
	// children's lock first, so a child never passes on a stale parent.
	// Nil for a top-level kind.
	Parent *Row
}

// ChildScope is one child kind of a guarded record: its records are under
// the record, and All when the child kind guards the whole business.
type ChildScope struct {
	Kind string
	All  bool
}

// Store keeps one module's records. Every write saves its audit event with
// it, in one transaction. Nothing is deleted.
type Store interface {
	Insert(ctx context.Context, r Row, e audit.Event, g *Guard) error
	// Update saves ref, status, dates, quantity, sealed fields, version and
	// updated time when the stored record is at version r.Version-1;
	// otherwise ErrConflict. Kind, parent and creator never change.
	Update(ctx context.Context, r Row, e audit.Event, g *Guard) error
	Get(ctx context.Context, tenantID, id string) (Row, error)
	// List is the query's records, oldest first (by date, then creation),
	// at most MaxList unless the query asks for All.
	List(ctx context.Context, tenantID string, q Query) ([]Row, error)
}

// MemoryStore is a Store in memory, for tests. Events holds every audit
// event a write saved.
type MemoryStore struct {
	mu     sync.Mutex
	rows   map[string]Row
	Events []audit.Event
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore { return &MemoryStore{rows: map[string]Row{}} }

func cloneRow(r Row) Row {
	r.Sealed = append([]byte(nil), r.Sealed...)
	return r
}

// SortRows orders rows by date, then creation, then id.
func SortRows(rs []Row) {
	sort.Slice(rs, func(i, j int) bool {
		if rs[i].Day != rs[j].Day {
			return rs[i].Day < rs[j].Day
		}
		if !rs[i].CreatedAt.Equal(rs[j].CreatedAt) {
			return rs[i].CreatedAt.Before(rs[j].CreatedAt)
		}
		return rs[i].ID < rs[j].ID
	})
}

func (m *MemoryStore) list(tenantID string, q Query) []Row {
	out := []Row{}
	for _, r := range m.rows {
		if r.TenantID != tenantID || r.Kind != q.Kind {
			continue
		}
		if (q.ParentID != "" && r.ParentID != q.ParentID) || (q.RefType != "" && r.RefType != q.RefType) || (q.RefID != "" && r.RefID != q.RefID) {
			continue
		}
		out = append(out, cloneRow(r))
	}
	SortRows(out)
	if !q.All && len(out) > MaxList {
		out = out[:MaxList]
	}
	return out
}

func (m *MemoryStore) guard(tenantID string, g *Guard) error {
	if g == nil {
		return nil
	}
	q := Query{Kind: g.Kind, All: true}
	if !g.All {
		q.ParentID = g.ParentID
	}
	sc := Scope{Siblings: m.list(tenantID, q)}
	for _, c := range g.Children {
		sc.Children = append(sc.Children, m.list(tenantID, Query{Kind: c.Kind, ParentID: g.ID, All: true})...)
	}
	if g.ParentID != "" {
		p, ok := m.rows[g.ParentID]
		if !ok || p.TenantID != tenantID {
			return ErrNotFound
		}
		p = cloneRow(p)
		sc.Parent = &p
	}
	return g.Check(sc)
}

func (m *MemoryStore) Insert(_ context.Context, r Row, e audit.Event, g *Guard) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.rows[r.ID]; dup {
		return ErrConflict
	}
	if err := m.guard(r.TenantID, g); err != nil {
		return err
	}
	m.rows[r.ID] = cloneRow(r)
	m.Events = append(m.Events, e)
	return nil
}

func (m *MemoryStore) Update(_ context.Context, r Row, e audit.Event, g *Guard) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.rows[r.ID]
	if !ok || old.TenantID != r.TenantID {
		return ErrNotFound
	}
	if old.Version != r.Version-1 {
		return ErrConflict
	}
	if err := m.guard(r.TenantID, g); err != nil {
		return err
	}
	r.Kind, r.ParentID, r.CreatedBy, r.CreatedAt = old.Kind, old.ParentID, old.CreatedBy, old.CreatedAt
	m.rows[r.ID] = cloneRow(r)
	m.Events = append(m.Events, e)
	return nil
}

func (m *MemoryStore) Get(_ context.Context, tenantID, id string) (Row, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[id]
	if !ok || r.TenantID != tenantID {
		return Row{}, ErrNotFound
	}
	return cloneRow(r), nil
}

func (m *MemoryStore) List(_ context.Context, tenantID string, q Query) ([]Row, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.list(tenantID, q), nil
}
