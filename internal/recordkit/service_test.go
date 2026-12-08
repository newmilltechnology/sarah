package recordkit

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
)

func newID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// testSpec is a small stock module: items, and append-only stock moves
// under an item whose sum may never go below zero.
func testSpec() Spec {
	office := Roles(authz.RoleAdmin, authz.RoleFrontDesk)
	return Spec{Module: "synthstock", Label: "SYNTH stock", Read: office, Write: office,
		Kinds: []Kind{
			{Name: "item", Label: "Item", Plural: "Items", Statuses: []string{"active", "retired"},
				Moves: map[string][]string{"active": {"retired"}, "retired": {"active"}},
				Fields: []Field{
					{Key: "name", Label: "Name", Type: Text, Required: true, List: true},
					{Key: "price", Label: "Price", Type: Money},
					{Key: "customer", Label: "Customer", Type: Ref, RefType: "customer"},
					{Key: "since", Label: "Since", Type: Date},
					{Key: "kind", Label: "Kind", Type: Choice, Choices: []string{"a", "b"}},
					{Key: "taxed", Label: "Taxed", Type: Bool},
					{Key: "notes", Label: "Notes", Type: LongText},
				}, DayField: "since"},
			{Name: "move", Label: "Move", Plural: "Moves", Parent: "item", AppendOnly: true, NewestFirst: true,
				Write: Roles(authz.RoleAdmin),
				Fields: []Field{
					{Key: "qty", Label: "Quantity", Type: Int, Required: true, Min: -1000, Max: 1000},
					{Key: "on", Label: "On", Type: Date, Required: true},
				}, DayField: "on", QtyField: "qty",
				Rule: func(_ context.Context, c Check) error {
					if c.Parent == nil || c.Parent.Status != "active" {
						return ErrConflict
					}
					var sum int64
					for _, s := range c.Siblings {
						sum += s.Int("qty")
					}
					if sum+c.New.Int("qty") < 0 {
						return ErrConflict
					}
					return nil
				}},
		},
		Views: []View{{Key: "stock", Label: "Stock", Build: func(_ context.Context, in ViewInput) (Table, error) {
			moves, err := in.Load("move")
			if err != nil {
				return Table{}, err
			}
			var sum int64
			for _, m := range moves {
				sum += m.Int("qty")
			}
			return Table{Title: "Stock", Columns: []string{"Total"}, Rows: [][]string{{MoneyText(sum * 100)}}}, nil
		}}},
	}
}

type fixture struct {
	svc               *Service
	store             *MemoryStore
	audit             *audit.MemoryStore
	admin, desk, clin authz.Actor
	other             authz.Actor
	now               time.Time
	refs              map[string]bool
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{store: NewMemoryStore(), audit: audit.NewMemoryStore(), now: time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC), refs: map[string]bool{}}
	tenant := newID(t)
	mk := func(tenant string, r authz.Role) authz.Actor {
		return authz.Actor{TenantID: tenant, UserID: newID(t), Role: r, MFAVerified: true}
	}
	f.admin, f.desk, f.clin, f.other = mk(tenant, authz.RoleAdmin), mk(tenant, authz.RoleFrontDesk), mk(tenant, authz.RoleClinician), mk(newID(t), authz.RoleAdmin)
	svc, err := New(Deps{Spec: testSpec(), Store: f.store, Writer: audit.NewWriter(f.audit), FieldKey: bytes.Repeat([]byte{7}, 32),
		Now: func() time.Time { return f.now },
		RefOK: func(_ context.Context, _ authz.Actor, typ, id string) error {
			if typ == "customer" && f.refs[id] {
				return nil
			}
			return errors.New("SYNTH no such record")
		}})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	return f
}

func TestSpecValidate(t *testing.T) {
	if err := testSpec().Validate(); err != nil {
		t.Fatal(err)
	}
	bad := []func(*Spec){
		func(s *Spec) { s.Module = "Bad" },
		func(s *Spec) { s.Read = nil },
		func(s *Spec) { s.Kinds[1].Parent = "nope" },
		func(s *Spec) { s.Kinds[0].Fields[0].Type = "blob" },
		func(s *Spec) {
			s.Kinds[0].Fields = append(s.Kinds[0].Fields, Field{Key: "c2", Label: "x", Type: Ref, RefType: "customer"})
		},
		func(s *Spec) { s.Kinds[0].DayField = "name" },
		func(s *Spec) { s.Kinds[0].Moves = map[string][]string{"active": {"gone"}} },
		func(s *Spec) { s.Kinds[1].Fields[0].Max = -2000 },
		func(s *Spec) { s.Kinds[0].Fields[1].Key = "name" },
		func(s *Spec) { s.Views = append(s.Views, s.Views[0]) },
	}
	for i, b := range bad {
		s := testSpec()
		b(&s)
		if err := s.Validate(); !errors.Is(err, ErrSpec) {
			t.Errorf("bad spec %d passed", i)
		}
	}
}

func TestNormalize(t *testing.T) {
	k, _ := testSpec().Kind("item")
	got, ok := k.Normalize(map[string]string{"name": "  SYNTH widget ", "price": "12.5", "taxed": "on", "kind": "a", "notes": "line one\r\nline two"})
	if !ok || got["name"] != "SYNTH widget" || got["price"] != "12.50" || got["taxed"] != "yes" || got["notes"] != "line one\nline two" {
		t.Fatalf("normalize %v %v", ok, got)
	}
	for _, in := range []map[string]string{
		{},
		{"name": "x", "extra": "y"},
		{"name": "x", "price": "1.234"},
		{"name": "x", "since": "2026-02-30"},
		{"name": "x", "kind": "c"},
		{"name": "x\x00"},
		{"name": strings.Repeat("x", 201)},
		{"name": "x", "customer": "not-a-uuid"},
	} {
		if _, ok := k.Normalize(in); ok {
			t.Errorf("accepted %v", in)
		}
	}
	if h, ok := ParseMoney("3.05"); !ok || h != 305 || MoneyText(-305) != "-3.05" || AddDays("2026-12-31", 1) != "2027-01-01" {
		t.Fatal("money or date helpers")
	}
}

func TestCreateListGetAndSeal(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	cust := newID(t)
	f.refs[cust] = true
	it, err := f.svc.Create(ctx, f.desk, "item", "", map[string]string{"name": "SYNTH widget", "customer": cust, "since": "2026-12-01"})
	if err != nil {
		t.Fatal(err)
	}
	if it.RefType != "customer" || it.RefID != cust || it.Fields["since"] != "2026-12-01" || it.Status != "active" || it.Version != 1 {
		t.Fatalf("item %+v", it)
	}
	row, _ := f.store.Get(ctx, f.desk.TenantID, it.ID)
	if bytes.Contains(row.Sealed, []byte("SYNTH")) || row.Day != "2026-12-01" {
		t.Fatal("name not sealed or date not plain")
	}
	if _, err := f.svc.Create(ctx, f.desk, "item", "", map[string]string{"name": "SYNTH x", "customer": newID(t)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown ref %v", err)
	}
	list, err := f.svc.List(ctx, f.desk, "item", ListQuery{Search: "widg"})
	if err != nil || len(list) != 1 {
		t.Fatalf("search %v %d", err, len(list))
	}
	if list, _ := f.svc.List(ctx, f.desk, "item", ListQuery{RefID: cust}); len(list) != 1 {
		t.Fatal("by ref")
	}
	if list, _ := f.svc.List(ctx, f.desk, "item", ListQuery{Search: "nothing"}); len(list) != 0 {
		t.Fatal("search miss")
	}
	if _, err := f.svc.List(ctx, f.other, "item", ListQuery{}); err != nil {
		t.Fatal(err)
	} else if l, _ := f.svc.List(ctx, f.other, "item", ListQuery{}); len(l) != 0 {
		t.Fatal("another business sees the item")
	}
	if _, err := f.svc.Get(ctx, f.other, it.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other business get %v", err)
	}
	d, err := f.svc.Get(ctx, f.desk, it.ID)
	if err != nil || d.Record.Fields["name"] != "SYNTH widget" || len(d.Children["move"]) != 0 {
		t.Fatalf("get %v %+v", err, d)
	}
}

func TestPermissions(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if _, err := f.svc.Create(ctx, f.clin, "item", "", map[string]string{"name": "SYNTH"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("clinician create %v", err)
	}
	if _, err := f.svc.Schema(ctx, f.clin); !errors.Is(err, ErrForbidden) {
		t.Fatalf("clinician schema %v", err)
	}
	it, _ := f.svc.Create(ctx, f.desk, "item", "", map[string]string{"name": "SYNTH"})
	if _, err := f.svc.Create(ctx, f.desk, "move", it.ID, map[string]string{"qty": "5", "on": "2026-12-07"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("front desk move %v", err)
	}
	if _, err := f.svc.Get(ctx, f.clin, it.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("clinician get %v", err)
	}
	s, err := f.svc.Schema(ctx, f.desk)
	if err != nil || len(s.Kinds) != 2 || !s.Kinds[0].Write || s.Kinds[1].Write || len(s.Views) != 1 {
		t.Fatalf("schema %v %+v", err, s)
	}
	refused := 0
	events, _ := f.audit.All(ctx, f.desk.TenantID)
	for _, e := range events {
		if strings.HasSuffix(e.Action, ActRefused) && e.Outcome == OutcomeDenied {
			refused++
		}
	}
	if refused < 3 {
		t.Fatalf("refusals audited %d", refused)
	}
}

func TestGuardAppendOnlyMovesAndVersions(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	it, _ := f.svc.Create(ctx, f.admin, "item", "", map[string]string{"name": "SYNTH"})
	add := func(q string) error {
		f.now = f.now.Add(time.Second)
		_, err := f.svc.Create(ctx, f.admin, "move", it.ID, map[string]string{"qty": q, "on": "2026-12-07"})
		return err
	}
	if err := add("10"); err != nil {
		t.Fatal(err)
	}
	if err := add("-11"); !errors.Is(err, ErrConflict) {
		t.Fatalf("below zero %v", err)
	}
	if err := add("-10"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Create(ctx, f.admin, "move", "", map[string]string{"qty": "1", "on": "2026-12-07"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("move with no parent %v", err)
	}
	d, _ := f.svc.Get(ctx, f.admin, it.ID)
	if len(d.Children["move"]) != 2 || d.Children["move"][0].Int("qty") != -10 {
		t.Fatalf("children newest first %+v", d.Children["move"])
	}
	if _, err := f.svc.Update(ctx, f.admin, d.Children["move"][0].ID, 1, map[string]string{"qty": "1", "on": "2026-12-07"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("append-only edit %v", err)
	}
	up, err := f.svc.Update(ctx, f.admin, it.ID, 1, map[string]string{"name": "SYNTH two"})
	if err != nil || up.Version != 2 {
		t.Fatalf("update %v %+v", err, up)
	}
	if _, err := f.svc.Update(ctx, f.admin, it.ID, 1, map[string]string{"name": "SYNTH three"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale %v", err)
	}
	if _, err := f.svc.Move(ctx, f.admin, it.ID, 2, "gone"); !errors.Is(err, ErrConflict) {
		t.Fatalf("bad move %v", err)
	}
	mv, err := f.svc.Move(ctx, f.admin, it.ID, 2, "retired")
	if err != nil || mv.Status != "retired" || mv.Fields["name"] != "SYNTH two" {
		t.Fatalf("move %v %+v", err, mv)
	}
	if err := add("1"); !errors.Is(err, ErrConflict) {
		t.Fatalf("move under a retired item %v", err)
	}
	if l, _ := f.svc.List(ctx, f.admin, "item", ListQuery{Status: "active"}); len(l) != 0 {
		t.Fatal("status filter")
	}
	tab, err := f.svc.Report(ctx, f.admin, "stock")
	if err != nil || tab.Rows[0][0] != "0.00" {
		t.Fatalf("report %v %+v", err, tab)
	}
	if _, err := f.svc.Report(ctx, f.desk, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown report %v", err)
	}
}

func TestMigrationTemplate(t *testing.T) {
	up := TableSQL("synthstock", 99001)
	if CheckMigration("synthstock", 99001, strings.ReplaceAll(up, "\n", "\r\n"), DownSQL("synthstock")) != nil {
		t.Fatal("template does not check")
	}
	if CheckMigration("synthstock", 99001, up+"-- more\n", DownSQL("synthstock")) == nil {
		t.Fatal("changed template checks")
	}
	for _, want := range []string{"FORCE ROW LEVEL SECURITY", "synthetic boolean NOT NULL", "GRANT SELECT, INSERT ON synthstock_records"} {
		if !strings.Contains(up, want) {
			t.Errorf("template lacks %q", want)
		}
	}
	for _, line := range strings.Split(up, "\n") {
		l := strings.ToUpper(strings.TrimSpace(line))
		if !strings.HasPrefix(l, "--") && (strings.Contains(l, "DELETE") || strings.Contains(l, "TRUNCATE")) {
			t.Errorf("template grants or runs a delete: %s", line)
		}
	}
}

// An edit re-checks a reference only when it changes: once the record it
// points at can no longer be opened, the rest of the record still edits,
// but the reference cannot be moved to another unknown record.
func TestRefCheckedWhenChanged(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	cust := newID(t)
	f.refs[cust] = true
	it, err := f.svc.Create(ctx, f.desk, "item", "", map[string]string{"name": "SYNTH widget", "customer": cust})
	if err != nil {
		t.Fatal(err)
	}
	f.refs[cust] = false
	it, err = f.svc.Update(ctx, f.desk, it.ID, it.Version, map[string]string{"name": "SYNTH widget two", "customer": cust})
	if err != nil || it.Fields["name"] != "SYNTH widget two" {
		t.Fatalf("edit with the same reference: %v", err)
	}
	if _, err := f.svc.Update(ctx, f.desk, it.ID, it.Version, map[string]string{"name": "SYNTH widget", "customer": newID(t)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("moved to an unknown reference: %v", err)
	}
}
