package migrations

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

// Every row these tests write is synthetic: SYNTH names, synthetic = true,
// random ids and random token hashes.

var telehealthTables = []string{"telehealth_visits", "telehealth_join_tokens"}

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

func dropAll(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset test database: %v", err)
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

func randomHash(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("random hash: %v", err)
	}
	return b
}

func mergedFS(t *testing.T) fs.FS {
	t.Helper()
	merged, err := migrate.Merge(coremigrations.FS, FS)
	if err != nil {
		t.Fatalf("migrate.Merge(core, telehealth): %v", err)
	}
	return merged
}

func setUp(ctx context.Context, t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	dropAll(ctx, t, pool)
	t.Cleanup(func() { dropAll(ctx, t, pool) })
	if err := migrate.Up(ctx, pool, mergedFS(t)); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	return pool
}

// seed holds one synthetic tenant with one clinician.
type seed struct{ tenant, clinician string }

func seedTenant(ctx context.Context, t *testing.T, pool *pgxpool.Pool, name string) seed {
	t.Helper()
	s := seed{tenant: newID(t), clinician: newID(t)}
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
		s.tenant, "SYNTH-telehealth-"+name); err != nil {
		t.Fatalf("insert synthetic tenant: %v", err)
	}
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, s.tenant); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			`INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, synthetic)
			 VALUES ($1, $2, $3, $4, 'clinician', $5, true)`,
			s.clinician, s.tenant, "SYNTH-telehealth-"+name+"@example.invalid", "SYNTH Clinician "+name, "SYNTH-unusable-hash")
		return err
	})
	if err != nil {
		t.Fatalf("insert synthetic clinician: %v", err)
	}
	return s
}

// appTx runs fn as newmill_app inside tenant, in a transaction that is rolled
// back afterwards.
func appTx(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenant string, fn func(tx pgx.Tx)) {
	t.Helper()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SET ROLE newmill_app`); err != nil {
		t.Skipf("cannot assume role newmill_app: %v", err)
	}
	defer func() { _, _ = conn.Exec(context.WithoutCancel(ctx), `RESET ROLE`) }()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenant); err != nil {
		t.Fatalf("set app.tenant_id: %v", err)
	}
	fn(tx)
}

// try runs one statement under a savepoint, so a refused statement does not
// end the transaction, and returns its SQLSTATE ("" when it worked).
func try(ctx context.Context, t *testing.T, tx pgx.Tx, sql string, args ...any) string {
	t.Helper()
	sp, err := tx.Begin(ctx)
	if err != nil {
		t.Fatalf("savepoint: %v", err)
	}
	_, err = sp.Exec(ctx, sql, args...)
	if err == nil {
		if err := sp.Commit(ctx); err != nil {
			t.Fatalf("release savepoint: %v", err)
		}
		return ""
	}
	_ = sp.Rollback(ctx)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	t.Fatalf("statement failed without a PostgreSQL error: %v", err)
	return ""
}

const insertVisit = `INSERT INTO telehealth_visits (id, tenant_id, appointment_id, clinician_id, provider, status, synthetic)
	VALUES ($1, $2, $3, $4, 'p2p', $5, true)`

const insertToken = `INSERT INTO telehealth_join_tokens (id, tenant_id, visit_id, role, token_hash, expires_at, synthetic)
	VALUES ($1, $2, $3, $4, $5, now() + interval '1 hour', true)`

func TestTelehealthMigrationsUpDownCleanly(t *testing.T) {
	ctx := context.Background()
	pool := setUp(ctx, t)
	merged := mergedFS(t)
	migs, err := migrate.FromFS(merged)
	if err != nil {
		t.Fatalf("FromFS: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_name = ANY($1)`,
		telehealthTables).Scan(&n); err != nil {
		t.Fatalf("count tables: %v", err)
	}
	if n != len(telehealthTables) {
		t.Fatalf("%d telehealth tables after Up, want %d", n, len(telehealthTables))
	}
	down := 0
	for {
		ok, err := migrate.Down(ctx, pool, merged)
		if err != nil {
			t.Fatalf("migrate.Down: %v", err)
		}
		if !ok {
			break
		}
		down++
	}
	if down != len(migs) {
		t.Errorf("rolled back %d, want %d", down, len(migs))
	}
}

func TestTelehealthRulesAndIsolation(t *testing.T) {
	ctx := context.Background()
	pool := setUp(ctx, t)
	a := seedTenant(ctx, t, pool, "a")
	b := seedTenant(ctx, t, pool, "b")
	appt := newID(t)
	visitA := newID(t)
	visitB := newID(t)

	// Tenant B's visit and token, written as newmill_app inside tenant B.
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if _, err := conn.Exec(ctx, `SET ROLE newmill_app`); err != nil {
		conn.Release()
		t.Skipf("cannot assume role newmill_app: %v", err)
	}
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, b.tenant); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, insertVisit, visitB, b.tenant, newID(t), b.clinician, "scheduled"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, insertToken, newID(t), b.tenant, visitB, "client", randomHash(t, 32))
		return err
	})
	_, _ = conn.Exec(context.WithoutCancel(ctx), `RESET ROLE`)
	conn.Release()
	if err != nil {
		t.Fatalf("seed tenant B visit: %v", err)
	}

	appTx(ctx, t, pool, a.tenant, func(tx pgx.Tx) {
		if code := try(ctx, t, tx, insertVisit, visitA, a.tenant, appt, a.clinician, "scheduled"); code != "" {
			t.Fatalf("insert visit as newmill_app: SQLSTATE %s", code)
		}
		if code := try(ctx, t, tx, insertToken, newID(t), a.tenant, visitA, "client", randomHash(t, 32)); code != "" {
			t.Fatalf("insert token as newmill_app: SQLSTATE %s", code)
		}

		// A second live visit for the same appointment is refused.
		if code := try(ctx, t, tx, insertVisit, newID(t), a.tenant, appt, a.clinician, "waiting"); code != "23505" {
			t.Errorf("second live visit: SQLSTATE %q, want 23505", code)
		}
		// Once the first has ended, a new one is allowed.
		if code := try(ctx, t, tx, `UPDATE telehealth_visits SET status = 'ended' WHERE id = $1`, visitA); code != "" {
			t.Fatalf("end visit: SQLSTATE %s", code)
		}
		if code := try(ctx, t, tx, insertVisit, newID(t), a.tenant, appt, a.clinician, "scheduled"); code != "" {
			t.Errorf("new visit after the first ended: SQLSTATE %s", code)
		}

		// Bad values are refused.
		if code := try(ctx, t, tx, insertVisit, newID(t), a.tenant, newID(t), a.clinician, "open"); code != "23514" {
			t.Errorf("bad status: SQLSTATE %q, want 23514", code)
		}
		if code := try(ctx, t, tx, insertToken, newID(t), a.tenant, visitA, "guest", randomHash(t, 32)); code != "23514" {
			t.Errorf("bad role: SQLSTATE %q, want 23514", code)
		}
		if code := try(ctx, t, tx, insertToken, newID(t), a.tenant, visitA, "client", randomHash(t, 31)); code != "23514" {
			t.Errorf("31-byte hash: SQLSTATE %q, want 23514", code)
		}

		// Tenant B's rows are invisible, and can't be written into tenant B.
		var visits, tokens int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM telehealth_visits WHERE tenant_id = $1`, b.tenant).Scan(&visits); err != nil {
			t.Fatalf("count B visits: %v", err)
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM telehealth_join_tokens WHERE tenant_id = $1`, b.tenant).Scan(&tokens); err != nil {
			t.Fatalf("count B tokens: %v", err)
		}
		if visits != 0 || tokens != 0 {
			t.Errorf("tenant A sees %d of B's visits and %d of B's tokens", visits, tokens)
		}
		if code := try(ctx, t, tx, insertVisit, newID(t), b.tenant, newID(t), b.clinician, "scheduled"); code != "42501" {
			t.Errorf("insert into tenant B from A: SQLSTATE %q, want 42501", code)
		}

		// No DELETE for the app role.
		for _, table := range telehealthTables {
			if code := try(ctx, t, tx, `DELETE FROM `+table); code != "42501" {
				t.Errorf("DELETE FROM %s: SQLSTATE %q, want 42501", table, code)
			}
		}
	})
}
