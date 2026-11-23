package msgpg_test

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/messaging/migrations"
	"newmill-platform/internal/modules/messaging/msgpg"
	"newmill-platform/internal/modules/messaging/storetest"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

// These tests run only when NEWMILL_TEST_DB_DSN names the test database.
// They reset it, apply the core and messaging migrations, and write
// synthetic rows only. The login owns the tables; FORCE ROW LEVEL SECURITY
// applies to it, so tenant scope is the database's, not the store's.

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("NEWMILL_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("NEWMILL_TEST_DB_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, testdb.LockKey); err != nil {
		conn.Release()
		t.Fatalf("lock: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock(hashtext($1))`, testdb.LockKey)
		conn.Release()
	})
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset: %v", err)
	}
	fsys, err := migrate.Merge(coremigrations.FS, migrations.FS)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if err := migrate.Up(ctx, pool, fsys); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return pool
}

func tenant(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, 'SYNTH clinic', '{}', true)`, id); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	return id
}

func TestPGStoreContract(t *testing.T) {
	pool := testPool(t)
	storetest.Run(t, msgpg.New(pool), tenant(t, pool), tenant(t, pool))
}

func TestPGNoTenantSeesNothing(t *testing.T) {
	pool := testPool(t)
	a := tenant(t, pool)
	storetest.Run(t, msgpg.New(pool), a, tenant(t, pool))
	// Without app.tenant_id set, row level security refuses the read or
	// shows no rows.
	var n int
	err := pool.QueryRow(context.Background(), `SELECT count(*) FROM messaging_conversations`).Scan(&n)
	if err == nil && n != 0 {
		t.Fatalf("rows visible without a tenant: %d", n)
	}
}

func TestPGAppRoleCannotRewriteMessages(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE newmill_app`); err != nil {
		t.Skip("this login may not act as newmill_app")
	}
	if _, err := tx.Exec(ctx, `UPDATE messaging_messages SET body_enc = body_enc`); err == nil {
		t.Fatal("newmill_app may update a message body")
	}
}
