package claimspg

import (
	"context"
	"os"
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
	for _, table := range []string{"claims", "claim_payers", "claim_coverages", "claim_remittances", "claim_submissions"} {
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

func TestMigrationsGoDownAndUpOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool := setup(ctx, t)
	merged, err := migrate.Merge(coremigrations.FS, claimmigrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := migrate.Down(ctx, pool, merged); err != nil {
			t.Fatalf("Down %d: %v", i, err)
		}
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'
		AND table_name IN ('claims', 'claim_lines', 'claim_payers', 'claim_coverages', 'claim_submissions', 'claim_remittances')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d claims tables left after five downs", n)
	}
	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatalf("Up again: %v", err)
	}
}
