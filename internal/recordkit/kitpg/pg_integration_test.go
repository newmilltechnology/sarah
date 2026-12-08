package kitpg

import (
	"bytes"
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

// testPools returns the owner's pool, which migrates, and a pool that runs
// as newmill_app, so the test meets the app's grants and row security.
func testPools(ctx context.Context, t *testing.T) (owner, app *pgxpool.Pool) {
	t.Helper()
	dsn := os.Getenv("NEWMILL_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("NEWMILL_TEST_DB_DSN is not set; skipping PostgreSQL integration test")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("NEWMILL_TEST_DB_DSN could not be parsed as a connection string")
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping test database: %v", err)
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire connection for test lock: %v", err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, testdb.LockKey); err != nil {
		conn.Release()
		t.Fatalf("acquire test lock: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, testdb.LockKey)
		conn.Release()
	})
	var ownerOK, appOK bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_owner'),
		EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_app')`).Scan(&ownerOK, &appOK); err != nil {
		t.Fatalf("check roles: %v", err)
	}
	if !ownerOK || !appOK {
		t.Skip("roles newmill_owner and newmill_app are missing; run the dev setup before running integration tests")
	}
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset test database: %v", err)
	}
	t.Cleanup(func() { _ = testdb.Reset(context.WithoutCancel(ctx), pool) })
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("parse test DSN")
	}
	cfg.ConnConfig.RuntimeParams["role"] = "newmill_app"
	app, err = pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal("app pool")
	}
	t.Cleanup(app.Close)
	return pool, app
}

func newID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatalf("new uuid: %v", err)
	}
	return id
}

const module = "synthkit"

func kitSpec() recordkit.Spec {
	all := recordkit.Roles(authz.RoleAdmin)
	return recordkit.Spec{Module: module, Label: "SYNTH kit", Read: all, Write: all, Kinds: []recordkit.Kind{
		{Name: "item", Label: "Item", Plural: "Items", Statuses: []string{"active", "retired"}, Moves: map[string][]string{"active": {"retired"}},
			Fields: []recordkit.Field{{Key: "name", Label: "Name", Type: recordkit.Text, Required: true},
				{Key: "customer", Label: "Customer", Type: recordkit.Ref, RefType: "customer"}},
			// An item retires only when its moves sum to zero.
			Rule: func(_ context.Context, c recordkit.Check) error {
				if c.Old == nil || c.New.Status != "retired" {
					return nil
				}
				var sum int64
				for _, m := range c.Children {
					sum += m.Int("qty")
				}
				if sum != 0 {
					return recordkit.ErrConflict
				}
				return nil
			}},
		{Name: "move", Label: "Move", Plural: "Moves", Parent: "item", AppendOnly: true, DayField: "on", EndField: "until", QtyField: "qty",
			Fields: []recordkit.Field{{Key: "qty", Label: "Qty", Type: recordkit.Int, Required: true, Min: -100, Max: 100},
				{Key: "on", Label: "On", Type: recordkit.Date, Required: true}, {Key: "until", Label: "Until", Type: recordkit.Date}},
			Rule: func(_ context.Context, c recordkit.Check) error {
				if c.Parent == nil || c.Parent.Status != "active" {
					return recordkit.ErrConflict
				}
				sum := c.New.Int("qty")
				for _, s := range c.Siblings {
					sum += s.Int("qty")
				}
				if sum < 0 {
					return recordkit.ErrConflict
				}
				return nil
			}},
	}}
}

func TestStoreOverPostgres(t *testing.T) {
	ctx := context.Background()
	owner, app := testPools(ctx, t)
	kit := fstest.MapFS{
		"99001_synthkit.up.sql":   {Data: []byte(recordkit.TableSQL(module, 99001))},
		"99001_synthkit.down.sql": {Data: []byte(recordkit.DownSQL(module))},
	}
	merged, err := migrate.Merge(coremigrations.FS, kit)
	if err != nil {
		t.Fatalf("merge migrations: %v", err)
	}
	if err := migrate.Up(ctx, owner, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	tenantA, tenantB := newID(t), newID(t)
	for i, tenant := range []string{tenantA, tenantB} {
		if err := tenancy.WithTenant(ctx, owner, tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
				tenant, []string{"SYNTH-kit-a", "SYNTH-kit-b"}[i])
			return err
		}); err != nil {
			t.Fatalf("tenant: %v", err)
		}
	}
	store, err := New(app, module, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(app, "Bad; DROP", true); err == nil {
		t.Fatal("bad module name accepted")
	}
	cust := newID(t)
	svc, err := recordkit.New(recordkit.Deps{Spec: kitSpec(), Store: store, Writer: audit.NewWriter(audit.NewMemoryStore()),
		FieldKey: bytes.Repeat([]byte{9}, 32), Now: func() time.Time { return time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC) },
		RefOK: func(context.Context, authz.Actor, string, string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	a := authz.Actor{TenantID: tenantA, UserID: newID(t), Role: authz.RoleAdmin, MFAVerified: true}
	b := authz.Actor{TenantID: tenantB, UserID: newID(t), Role: authz.RoleAdmin, MFAVerified: true}
	it, err := svc.Create(ctx, a, "item", "", map[string]string{"name": "SYNTH widget", "customer": cust})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := svc.Create(ctx, a, "move", it.ID, map[string]string{"qty": "5", "on": "2026-12-01", "until": "2026-12-03"}); err != nil {
		t.Fatalf("move: %v", err)
	}
	if _, err := svc.Create(ctx, a, "move", it.ID, map[string]string{"qty": "-6", "on": "2026-12-02"}); !errors.Is(err, recordkit.ErrConflict) {
		t.Fatalf("below zero: %v", err)
	}
	// Ten takes of one at once from a stock of five: the lock lets five in.
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.Create(ctx, a, "move", it.ID, map[string]string{"qty": "-1", "on": "2026-12-04"}); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if ok != 5 {
		t.Fatalf("concurrent takes saved %d, want 5", ok)
	}
	d, err := svc.Get(ctx, a, it.ID)
	if err != nil || len(d.Children["move"]) != 6 || d.Children["move"][0].Fields["until"] != "2026-12-03" || d.Record.RefID != cust {
		t.Fatalf("detail %v %+v", err, d)
	}
	if l, err := svc.List(ctx, a, "item", recordkit.ListQuery{RefID: cust}); err != nil || len(l) != 1 {
		t.Fatalf("by ref %v %d", err, len(l))
	}
	if _, err := svc.Update(ctx, a, it.ID, 1, map[string]string{"name": "SYNTH renamed"}); err != nil {
		t.Fatalf("update: %v", err)
	}
	if _, err := svc.Update(ctx, a, it.ID, 1, map[string]string{"name": "SYNTH stale"}); !errors.Is(err, recordkit.ErrConflict) {
		t.Fatalf("stale: %v", err)
	}
	if _, err := svc.Create(ctx, a, "move", it.ID, map[string]string{"qty": "1", "on": "2026-12-05"}); err != nil {
		t.Fatalf("restock: %v", err)
	}
	if _, err := svc.Move(ctx, a, it.ID, 2, "retired"); !errors.Is(err, recordkit.ErrConflict) {
		t.Fatalf("retired with stock left: %v", err)
	}
	if _, err := svc.Create(ctx, a, "move", it.ID, map[string]string{"qty": "-1", "on": "2026-12-06"}); err != nil {
		t.Fatalf("take the last: %v", err)
	}
	if _, err := svc.Move(ctx, a, it.ID, 2, "retired"); err != nil {
		t.Fatalf("move status: %v", err)
	}
	if _, err := svc.Create(ctx, a, "move", it.ID, map[string]string{"qty": "1", "on": "2026-12-07"}); !errors.Is(err, recordkit.ErrConflict) {
		t.Fatalf("move under a retired item: %v", err)
	}
	// Edits to an item and moves under it at once: the item's change takes
	// the moves' lock after its own, a move takes only its own, so every
	// call ends in a save or a refusal, never a deadlock.
	it2, err := svc.Create(ctx, a, "item", "", map[string]string{"name": "SYNTH busy"})
	if err != nil {
		t.Fatal(err)
	}
	var bad []error
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var err error
			if i%3 == 0 {
				cur, gerr := svc.Get(ctx, a, it2.ID)
				if gerr == nil {
					_, err = svc.Update(ctx, a, it2.ID, cur.Record.Version, map[string]string{"name": "SYNTH busy"})
				}
			} else {
				_, err = svc.Create(ctx, a, "move", it2.ID, map[string]string{"qty": "1", "on": "2026-12-04"})
			}
			if err != nil && !errors.Is(err, recordkit.ErrConflict) {
				mu.Lock()
				bad = append(bad, err)
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if len(bad) != 0 {
		t.Fatalf("concurrent item edits and moves: %v", bad)
	}
	if _, err := svc.Get(ctx, b, it.ID); !errors.Is(err, recordkit.ErrNotFound) {
		t.Fatalf("other business: %v", err)
	}
	if l, err := svc.List(ctx, b, "item", recordkit.ListQuery{}); err != nil || len(l) != 0 {
		t.Fatalf("other business list %v %d", err, len(l))
	}
	var raw []byte
	if err := tenancy.WithTenant(ctx, owner, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT fields_enc FROM synthkit_records WHERE id = $1`, it.ID).Scan(&raw)
	}); err != nil || bytes.Contains(raw, []byte("SYNTH")) {
		t.Fatalf("fields not sealed: %v", err)
	}
	if err := tenancy.WithTenant(ctx, app, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM synthkit_records WHERE id = $1`, it.ID)
		return err
	}); err == nil {
		t.Fatal("app deleted a record")
	}
	var outbox int
	if err := tenancy.WithTenant(ctx, owner, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM audit_outbox WHERE object_type LIKE 'synthkit.%'`).Scan(&outbox)
	}); err != nil || outbox < 9 {
		t.Fatalf("audit outbox rows %d %v", outbox, err)
	}
}
