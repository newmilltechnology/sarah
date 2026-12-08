package recordkit

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
)

// spyStore is a MemoryStore that keeps every guard and list query it is
// given.
type spyStore struct {
	*MemoryStore
	guards  []*Guard
	queries []Query
}

func (s *spyStore) Insert(ctx context.Context, r Row, e audit.Event, g *Guard) error {
	s.guards = append(s.guards, g)
	return s.MemoryStore.Insert(ctx, r, e, g)
}

func (s *spyStore) Update(ctx context.Context, r Row, e audit.Event, g *Guard) error {
	s.guards = append(s.guards, g)
	return s.MemoryStore.Update(ctx, r, e, g)
}

func (s *spyStore) List(ctx context.Context, tenantID string, q Query) ([]Row, error) {
	s.queries = append(s.queries, q)
	return s.MemoryStore.List(ctx, tenantID, q)
}

// boxSpec: a box holds append-only entries; a box closes only when its
// entries sum to zero, and an entry goes only into an open box. A shelf
// has no rule of its own; its child, a slot, does.
func boxSpec(seen *[]int) Spec {
	all := Roles(authz.RoleAdmin)
	return Spec{Module: "synthbox", Label: "SYNTH box", Read: all, Write: all, Kinds: []Kind{
		{Name: "box", Label: "Box", Plural: "Boxes", Statuses: []string{"open", "closed"}, Moves: map[string][]string{"open": {"closed"}, "closed": {"open"}},
			Fields: []Field{{Key: "name", Label: "Name", Type: Text, Required: true}},
			Rule: func(_ context.Context, c Check) error {
				*seen = append(*seen, len(c.Children))
				if c.Old == nil || c.New.Status != "closed" {
					return nil
				}
				var sum int64
				for _, e := range c.Children {
					sum += e.Int("qty")
				}
				if sum != 0 {
					return ErrConflict
				}
				return nil
			}},
		{Name: "entry", Label: "Entry", Plural: "Entries", Parent: "box", AppendOnly: true, QtyField: "qty",
			Fields: []Field{{Key: "qty", Label: "Qty", Type: Int, Required: true, Min: -100, Max: 100}},
			Rule: func(_ context.Context, c Check) error {
				if c.Parent == nil || c.Parent.Status != "open" {
					return ErrConflict
				}
				return nil
			}},
		{Name: "shelf", Label: "Shelf", Plural: "Shelves", Statuses: []string{"up", "down"}, Moves: map[string][]string{"up": {"down"}},
			Fields: []Field{{Key: "name", Label: "Name", Type: Text, Required: true}}},
		{Name: "slot", Label: "Slot", Plural: "Slots", Parent: "shelf",
			Fields: []Field{{Key: "name", Label: "Name", Type: Text, Required: true}},
			Rule: func(_ context.Context, c Check) error {
				if c.Parent == nil || c.Parent.Status != "up" {
					return ErrConflict
				}
				return nil
			}},
	}}
}

func TestGuardChildrenAndParentUnderLock(t *testing.T) {
	ctx := context.Background()
	var seen []int
	store := &spyStore{MemoryStore: NewMemoryStore()}
	now := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)
	svc, err := New(Deps{Spec: boxSpec(&seen), Store: store, Writer: audit.NewWriter(audit.NewMemoryStore()),
		FieldKey: bytes.Repeat([]byte{5}, 32), Now: func() time.Time { return now },
		RefOK: func(context.Context, authz.Actor, string, string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	a := authz.Actor{TenantID: newID(t), UserID: newID(t), Role: authz.RoleAdmin, MFAVerified: true}
	box, err := svc.Create(ctx, a, "box", "", map[string]string{"name": "SYNTH box"})
	if err != nil {
		t.Fatal(err)
	}
	if g := store.guards[len(store.guards)-1]; g == nil || len(g.Children) != 0 {
		t.Fatalf("a create reads no children: %+v", g)
	}
	for _, q := range []string{"5", "-2"} {
		if _, err := svc.Create(ctx, a, "entry", box.ID, map[string]string{"qty": q}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Move(ctx, a, box.ID, box.Version, "closed"); !errors.Is(err, ErrConflict) {
		t.Fatalf("closed a box that still holds 3: %v", err)
	}
	if got := seen[len(seen)-1]; got != 2 {
		t.Fatalf("the box's rule saw %d children, want 2", got)
	}
	if g := store.guards[len(store.guards)-1]; len(g.Children) != 1 || g.Children[0].Kind != "entry" || g.ID != box.ID {
		t.Fatalf("guard children %+v", g)
	}
	if _, err := svc.Create(ctx, a, "entry", box.ID, map[string]string{"qty": "-3"}); err != nil {
		t.Fatal(err)
	}
	closed, err := svc.Move(ctx, a, box.ID, box.Version, "closed")
	if err != nil {
		t.Fatalf("close an empty box: %v", err)
	}
	if _, err := svc.Create(ctx, a, "entry", box.ID, map[string]string{"qty": "1"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("entry into a closed box: %v", err)
	}
	if g := store.guards[len(store.guards)-1]; g == nil || len(g.Children) != 0 || g.ParentID != box.ID {
		t.Fatalf("an entry's guard: %+v", g)
	}
	// The parent the rule sees is the stored one, read under the lock, not
	// one the service read before: a box closed between the two is seen
	// closed.
	if _, err := svc.Move(ctx, a, box.ID, closed.Version, "open"); err != nil {
		t.Fatal(err)
	}
	r, _ := store.Get(ctx, a.TenantID, box.ID)
	stale := r
	stale.Status, stale.Version = "closed", r.Version+1
	if err := store.MemoryStore.Update(ctx, stale, audit.Event{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(ctx, a, "entry", box.ID, map[string]string{"qty": "1"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("entry passed on a parent read before the lock: %v", err)
	}
	// A shelf has no rule, but its slots do: changing a shelf still takes
	// the slots' lock; creating one takes none.
	shelf, err := svc.Create(ctx, a, "shelf", "", map[string]string{"name": "SYNTH shelf"})
	if err != nil {
		t.Fatal(err)
	}
	if g := store.guards[len(store.guards)-1]; g != nil {
		t.Fatalf("a shelf create took a guard: %+v", g)
	}
	if _, err := svc.Move(ctx, a, shelf.ID, shelf.Version, "down"); err != nil {
		t.Fatal(err)
	}
	if g := store.guards[len(store.guards)-1]; g == nil || len(g.Children) != 1 || g.Children[0].Kind != "slot" {
		t.Fatalf("a shelf change took no slot lock: %+v", g)
	}
	if _, err := svc.Create(ctx, a, "slot", shelf.ID, map[string]string{"name": "SYNTH slot"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("slot on a shelf that is down: %v", err)
	}
}

func TestEndNeedsDay(t *testing.T) {
	k := Kind{Name: "stay", Label: "Stay", Plural: "Stays", DayField: "from", EndField: "to",
		Fields: []Field{{Key: "from", Label: "From", Type: Date}, {Key: "to", Label: "To", Type: Date}}}
	for in, want := range map[[2]string]bool{
		{"", ""}:                     true,
		{"2026-12-01", ""}:           true,
		{"2026-12-01", "2026-12-01"}: true,
		{"2026-12-01", "2026-12-02"}: true,
		{"", "2026-12-02"}:           false,
		{"2026-12-02", "2026-12-01"}: false,
	} {
		m := map[string]string{}
		if in[0] != "" {
			m["from"] = in[0]
		}
		if in[1] != "" {
			m["to"] = in[1]
		}
		if _, ok := k.Normalize(m); ok != want {
			t.Errorf("normalize %v: %v, want %v", in, ok, want)
		}
	}
}

func TestListAllPastMaxList(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStore()
	tenant := newID(t)
	at := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	for i := 0; i <= MaxList; i++ {
		if err := m.Insert(ctx, Row{ID: newID(t), TenantID: tenant, Kind: "item", Version: 1, CreatedAt: at.Add(time.Duration(i) * time.Second)}, audit.Event{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	page, _ := m.List(ctx, tenant, Query{Kind: "item"})
	all, _ := m.List(ctx, tenant, Query{Kind: "item", All: true})
	if len(page) != MaxList || len(all) != MaxList+1 {
		t.Fatalf("page %d, all %d", len(page), len(all))
	}
	seen := 0
	g := &Guard{Kind: "item", All: true, Check: func(sc Scope) error { seen = len(sc.Siblings); return nil }}
	if err := m.Insert(ctx, Row{ID: newID(t), TenantID: tenant, Kind: "item", Version: 1, CreatedAt: at}, audit.Event{}, g); err != nil || seen != MaxList+1 {
		t.Fatalf("a guard saw %d of %d: %v", seen, MaxList+1, err)
	}
}

func TestReportReadsAll(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	spy := &spyStore{MemoryStore: f.store}
	f.svc.d.Store = spy
	if _, err := f.svc.Report(ctx, f.admin, "stock"); err != nil {
		t.Fatal(err)
	}
	if len(spy.queries) == 0 {
		t.Fatal("the view read nothing")
	}
	for _, q := range spy.queries {
		if !q.All {
			t.Fatalf("a view read a page: %+v", q)
		}
	}
}
