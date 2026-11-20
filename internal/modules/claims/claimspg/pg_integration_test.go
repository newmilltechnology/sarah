package claimspg

import (
	"context"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/claims/claimstore/storetest"
	claimmigrations "newmill-platform/internal/modules/claims/migrations"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

// Two tenants whose ids end in different hex digits, as storetest needs.
const (
	tenantA = "5e000000-0000-4000-8000-00000000aaa1"
	tenantB = "5e000000-0000-4000-8000-00000000bbb2"
)

func setup(ctx context.Context, t *testing.T) *pgxpool.Pool {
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
		t.Fatalf("acquire: %v", err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, testdb.LockKey); err != nil {
		conn.Release()
		t.Fatalf("lock: %v", err)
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
		t.Fatalf("reset: %v", err)
	}
	t.Cleanup(func() { _ = testdb.Reset(context.WithoutCancel(ctx), pool) })
	merged, err := migrate.Merge(coremigrations.FS, claimmigrations.FS)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	for _, id := range []string{tenantA, tenantB} {
		if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
			id, "SYNTH-claims-"+id[len(id)-4:]); err != nil {
			t.Fatalf("insert tenant: %v", err)
		}
	}
	return pool
}

// appRolePool runs every transaction as newmill_app, the role the server uses.
type appRolePool struct{ pool *pgxpool.Pool }

func (p appRolePool) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE newmill_app`); err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	return tx, nil
}

func TestStoreContractAsAppRoleOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool := setup(ctx, t)
	s, err := New(appRolePool{pool})
	if err != nil {
		t.Fatal(err)
	}
	storetest.Run(t, s, tenantA, tenantB)
}

func TestAppRoleCannotDeleteClaimsOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool := setup(ctx, t)
	for _, table := range claimsTables(t) {
		if table == "claim_lines" {
			// A draft claim's lines are replaced on edit, so the app may delete them.
			continue
		}
		tx, err := appRolePool{pool}.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenantA); err != nil {
			t.Fatal(err)
		}
		_, err = tx.Exec(ctx, `DELETE FROM `+pgx.Identifier{table}.Sanitize())
		_ = tx.Rollback(ctx)
		if err == nil {
			t.Errorf("DELETE FROM %s as newmill_app succeeded; it must be refused", table)
		}
	}
}

var createTableRE = regexp.MustCompile(`(?i)\bCREATE TABLE (\w+)`)

// claimsTables lists every table the claims module's own up migrations
// create, read from its embedded FS so a new migration is covered unasked.
func claimsTables(t *testing.T) []string {
	t.Helper()
	entries, err := fs.ReadDir(claimmigrations.FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".up.sql") {
			continue
		}
		b, err := fs.ReadFile(claimmigrations.FS, e.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range createTableRE.FindAllStringSubmatch(string(b), -1) {
			tables = append(tables, m[1])
		}
	}
	if len(tables) == 0 {
		t.Fatal("no CREATE TABLE found in the claims migrations")
	}
	return tables
}

func TestMigrationsGoDownAndUpOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool := setup(ctx, t)
	merged, err := migrate.Merge(coremigrations.FS, claimmigrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	// Step down exactly the claims module's own migrations, counted from its
	// embedded FS, so the core's stay applied.
	own, err := migrate.FromFS(claimmigrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if len(own) == 0 {
		t.Fatal("the claims module has no migrations")
	}
	for i := range own {
		if _, err := migrate.Down(ctx, pool, merged); err != nil {
			t.Fatalf("Down %d: %v", i, err)
		}
	}
	tables := claimsTables(t)
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'
		AND table_name = ANY($1)`, tables).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d of %d claims tables left after %d downs", n, len(tables), len(own))
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations WHERE version BETWEEN 9001 AND 9999`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("%d claims versions still recorded after %d downs", left, len(own))
	}
	var tenants bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.tables
		WHERE table_schema = 'public' AND table_name = 'tenants')`).Scan(&tenants); err != nil {
		t.Fatal(err)
	}
	if !tenants {
		t.Fatalf("%d downs went past the claims module into the core", len(own))
	}
	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatalf("Up again: %v", err)
	}
}
