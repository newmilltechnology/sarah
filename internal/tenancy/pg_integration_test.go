package tenancy

import (
	"context"
	"crypto/rand"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/migrate"
	"newmill-platform/internal/testdb"
	"newmill-platform/server/migrations"
)

var _ Pool = (*pgxpool.Pool)(nil)

const advisoryLockKey = "newmill-platform integration tests"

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
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, advisoryLockKey); err != nil {
		conn.Release()
		t.Fatalf("acquire test lock: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, advisoryLockKey)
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

func dropAll(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset test database: %v", err)
	}
}

func newTestUUID(t *testing.T) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("generate uuid: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	const hexDigits = "0123456789abcdef"
	out := make([]byte, 0, 36)
	for i, v := range b {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			out = append(out, '-')
		}
		out = append(out, hexDigits[v>>4], hexDigits[v&0x0f])
	}
	return string(out)
}

func TestTenantTransactionIsolation(t *testing.T) {
	ctx := context.Background()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	dropAll(ctx, t, pool)
	t.Cleanup(func() { dropAll(ctx, t, pool) })

	if err := migrate.Up(ctx, pool, migrations.FS); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}

	tenantA := newTestUUID(t)
	tenantB := newTestUUID(t)
	for _, tenant := range []struct{ id, name string }{
		{tenantA, "SYNTH-tenant-a"},
		{tenantB, "SYNTH-tenant-b"},
	} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
			tenant.id, tenant.name); err != nil {
			t.Fatalf("insert synthetic tenant: %v", err)
		}
	}

	userB := newTestUUID(t)
	err := WithTenant(ctx, pool, tenantB, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, mfa_enabled, synthetic)
			 VALUES ($1, $2, $3, $4, 'clinician', $5, false, true)`,
			userB, tenantB, "SYNTH-user-b@example.invalid", "SYNTH User B", "SYNTH-not-a-real-password-hash")
		return err
	})
	if err != nil {
		t.Fatalf("insert user for tenant B: %v", err)
	}

	err = WithTenant(ctx, pool, tenantB, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO care_team (tenant_id, clinician_id, client_ref) VALUES ($1, $2, $3)`,
			tenantB, userB, "5a5a5a5a-0000-4000-8000-000000000001") // a synthetic client id; client_ref is a uuid since migration 0009
		return err
	})
	if err != nil {
		t.Fatalf("insert care team row for tenant B: %v", err)
	}

	err = WithTenant(ctx, pool, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var users, teams int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM care_team`).Scan(&teams); err != nil {
			return err
		}
		if users != 0 {
			t.Errorf("tenant A sees %d users rows from tenant B without a tenant filter, want 0", users)
		}
		if teams != 0 {
			t.Errorf("tenant A sees %d care_team rows from tenant B without a tenant filter, want 0", teams)
		}
		var foreign int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE tenant_id = $1`, tenantB).Scan(&foreign); err != nil {
			return err
		}
		if foreign != 0 {
			t.Errorf("tenant A sees %d rows when filtering explicitly on tenant B, want 0", foreign)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("count rows as tenant A: %v", err)
	}

	err = WithTenant(ctx, pool, tenantB, func(ctx context.Context, tx pgx.Tx) error {
		var users, teams int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM care_team`).Scan(&teams); err != nil {
			return err
		}
		if users != 1 || teams != 1 {
			t.Errorf("tenant B sees users=%d care_team=%d, want 1 and 1", users, teams)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("count rows as tenant B: %v", err)
	}

	err = WithTenant(ctx, pool, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		// The refused insert aborts the transaction, so it runs inside a
		// savepoint that is rolled back, and the outer transaction can commit.
		sp, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		_, err = sp.Exec(ctx,
			`INSERT INTO care_team (tenant_id, clinician_id, client_ref) VALUES ($1, $2, $3)`,
			tenantB, userB, "5a5a5a5a-0000-4000-8000-000000000002")
		if err == nil {
			t.Error("insert tagged with another tenant was allowed")
		}
		return sp.Rollback(ctx)
	})
	if err != nil {
		t.Fatalf("attempt foreign-tenant insert: %v", err)
	}

	var unlocked int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&unlocked); err == nil {
		t.Error("query without app.tenant_id set was allowed; row level security is not denying by default")
	}
}
