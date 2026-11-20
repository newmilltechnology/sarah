package feepg

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	estmigrations "newmill-platform/internal/modules/estimates/migrations"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

func testPool(ctx context.Context, t *testing.T) *pgxpool.Pool {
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
	return pool
}

func lockTestDB(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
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
}

func requireRoles(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	var ownerOK, appOK bool
	err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_owner'), EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_app')`,
	).Scan(&ownerOK, &appOK)
	if err != nil {
		t.Fatalf("check roles: %v", err)
	}
	if !ownerOK || !appOK {
		t.Skip("roles newmill_owner and newmill_app are missing; run the dev setup before running integration tests")
	}
}

func newID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatalf("new uuid: %v", err)
	}
	return id
}

func inTenant(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantID, sql string, args ...any) {
	t.Helper()
	err := tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	})
	if err != nil {
		t.Fatalf("synthetic fixture insert: %v", err)
	}
}

func TestStoreContractOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset test database: %v", err)
	}
	t.Cleanup(func() { _ = testdb.Reset(context.WithoutCancel(ctx), pool) })
	merged, err := migrate.Merge(coremigrations.FS, estmigrations.FS)
	if err != nil {
		t.Fatalf("merge migrations: %v", err)
	}
	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}

	x := ids3{tenantA: newID(t), tenantB: newID(t), user: newID(t), client: newID(t), typeID: newID(t),
		feeID: newID(t), feeID2: newID(t)}
	for i, tenant := range []string{x.tenantA, x.tenantB} {
		inTenant(ctx, t, pool, tenant,
			`INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
			tenant, []string{"SYNTH-fees-a", "SYNTH-fees-b"}[i])
	}
	inTenant(ctx, t, pool, x.tenantA,
		`INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, mfa_enabled, synthetic)
		 VALUES ($1, $2, 'SYNTH-fees@example.invalid', 'SYNTH Clinician', 'clinician', 'SYNTH-not-a-real-password-hash', false, true)`,
		x.user, x.tenantA)

	st := New(pool, true)
	storeContract(t, st, x, func(tenant string) int {
		var n int
		err := tenancy.WithTenant(ctx, pool, tenant, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM audit_outbox WHERE tenant_id = $1 AND delivered_at IS NULL`, tenant).Scan(&n)
		})
		if err != nil {
			t.Fatalf("count pending audit records: %v", err)
		}
		return n
	})

	// Every row this store wrote is marked synthetic.
	for _, table := range []string{"fee_schedule", "billing_identity", "clinician_billing", "client_self_pay"} {
		var notSynthetic int
		err := tenancy.WithTenant(ctx, pool, x.tenantA, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{table}.Sanitize()+` WHERE NOT synthetic`).Scan(&notSynthetic)
		})
		if err != nil || notSynthetic != 0 {
			t.Fatalf("%s: %d rows not synthetic, %v", table, notSynthetic, err)
		}
	}
}
