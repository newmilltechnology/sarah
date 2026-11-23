package aipg_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/ai"
	"newmill-platform/internal/modules/ai/aimigrations"
	"newmill-platform/internal/modules/ai/aipg"
	"newmill-platform/internal/modules/ai/storetest"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

// These tests run only when NEWMILL_TEST_DB_DSN names the test database.
// They reset it, apply the core and ai migrations, and write synthetic rows
// only. The login owns the tables; FORCE ROW LEVEL SECURITY applies to it,
// so tenant scope is the database's, not the store's.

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
	fsys, err := migrate.Merge(coremigrations.FS, aimigrations.FS)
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
	storetest.Run(t, aipg.New(pool), tenant(t, pool), tenant(t, pool))
}

func TestPGNoTenantSeesNothing(t *testing.T) {
	pool := testPool(t)
	storetest.Run(t, aipg.New(pool), tenant(t, pool), tenant(t, pool))
	for _, table := range []string{"ai_requests", "ai_outputs"} {
		var n int
		err := pool.QueryRow(context.Background(), `SELECT count(*) FROM `+table).Scan(&n)
		if err == nil && n != 0 {
			t.Fatalf("%s rows visible without a tenant: %d", table, n)
		}
	}
}

// The app role may insert and read; it may change a sealed output only by
// rewriting output_enc (the purge blanks it), never its tenant, request or
// expiry, and may delete nothing.
func TestPGAppRoleGrants(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	tn := tenant(t, pool)
	s := aipg.New(pool)
	id, _ := ids.NewUUID()
	actor, _ := ids.NewUUID()
	now := time.Now().UTC()
	if err := s.Insert(ctx, ai.RequestRow{ID: id, TenantID: tn, ActionID: "synthmod.summary", ActorID: actor, SubjectType: "synthmod",
		SubjectID: "SYNTH-1", Status: ai.StatusQueued, InputSHA256: strings.Repeat("a", 64), CreatedAt: now, Synthetic: true}); err != nil {
		t.Fatal(err)
	}
	_ = s.Start(ctx, tn, id, now)
	if err := s.Finish(ctx, tn, id, ai.Finish{Status: ai.StatusReady, At: now, Output: &ai.OutputRow{TenantID: tn, RequestID: id,
		OutputEnc: []byte("SYNTH-not-ciphertext-" + strings.Repeat(".", 32)), ExpiresAt: now.Add(time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	try := func(stmt string) error {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SET LOCAL ROLE newmill_app`); err != nil {
			t.Skip("this login may not act as newmill_app")
		}
		if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tn); err != nil {
			t.Fatal(err)
		}
		_, err = tx.Exec(ctx, stmt)
		return err
	}
	if err := try(`UPDATE ai_outputs SET output_enc = ''::bytea`); err != nil {
		t.Fatalf("app role cannot blank an output: %v", err)
	}
	for _, stmt := range []string{
		`UPDATE ai_outputs SET expires_at = now() + interval '1 year'`,
		`UPDATE ai_outputs SET tenant_id = tenant_id`,
		`DELETE FROM ai_outputs`,
		`DELETE FROM ai_requests`,
		`UPDATE ai_requests SET input_sha256 = input_sha256`,
		`UPDATE ai_requests SET actor_id = actor_id`,
		`UPDATE ai_requests SET tenant_id = tenant_id`,
	} {
		if err := try(stmt); err == nil {
			t.Errorf("newmill_app may: %s", stmt)
		}
	}
}
