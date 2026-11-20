package pgkeys

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/identity/keys"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	"newmill-platform/server/migrations"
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
		t.Fatal("ping test database failed")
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

func newID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatalf("new uuid: %v", err)
	}
	return id
}

type fixture struct {
	pool                    *pgxpool.Pool
	tenantA, tenantB, userA string
	userB                   string
}

func setup(ctx context.Context, t *testing.T) fixture {
	t.Helper()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	var appOK bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_app')`).Scan(&appOK); err != nil || !appOK {
		t.Skip("role newmill_app is missing; run the dev setup before running integration tests")
	}
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset test database: %v", err)
	}
	t.Cleanup(func() { _ = testdb.Reset(context.WithoutCancel(ctx), pool) })
	if err := migrate.Up(ctx, pool, migrations.FS); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	fx := fixture{pool: pool, tenantA: newID(t), tenantB: newID(t), userA: newID(t), userB: newID(t)}
	for _, c := range []struct{ tenant, user, name string }{{fx.tenantA, fx.userA, "a"}, {fx.tenantB, fx.userB, "b"}} {
		err := tenancy.WithTenant(ctx, pool, c.tenant, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
				c.tenant, "SYNTH-keys-tenant-"+c.name); err != nil {
				return err
			}
			_, err := tx.Exec(ctx,
				`INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, mfa_enabled, synthetic)
				 VALUES ($1, $2, $3, 'SYNTH Keys', 'clinician', 'SYNTH-not-a-real-password-hash', false, true)`,
				c.user, c.tenant, "SYNTH-keys-"+c.name+"@example.invalid")
			return err
		})
		if err != nil {
			t.Fatalf("insert synthetic tenant and user: %v", err)
		}
	}
	return fx
}

func synthKey(t *testing.T, tenantID, userID string, cred byte) keys.Key {
	return keys.Key{ID: newID(t), TenantID: tenantID, UserID: userID, CredentialID: []byte{0x5e, cred},
		PublicKey: []byte{0x5e, 0x01}, AAGUID: make([]byte, 16), Name: "SYNTH key",
		CreatedAt: time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC), Synthetic: true}
}

func TestMigration0013UpAndDownOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setup(ctx, t)
	exists := func() bool {
		var ok bool
		if err := fx.pool.QueryRow(ctx, `SELECT to_regclass('user_keys') IS NOT NULL`).Scan(&ok); err != nil {
			t.Fatalf("look up user_keys: %v", err)
		}
		return ok
	}
	if !exists() {
		t.Fatal("after up, user_keys is missing")
	}
	// Roll back 0013 and every later core migration, so adding one later
	// does not break this test.
	all, err := migrate.FromFS(migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range all {
		if m.Version < 13 {
			continue
		}
		if rolled, err := migrate.Down(ctx, fx.pool, migrations.FS); err != nil || !rolled {
			t.Fatalf("migrate.Down = %v, %v; want one more rolled back", rolled, err)
		}
	}
	if exists() {
		t.Fatal("after 0013 down, user_keys is still there")
	}
	if err := migrate.Up(ctx, fx.pool, migrations.FS); err != nil {
		t.Fatalf("migrate.Up again: %v", err)
	}
}

func TestAddListMarkRemoveOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setup(ctx, t)
	s := New(fx.pool)
	k := synthKey(t, fx.tenantA, fx.userA, 1)
	if err := s.Add(ctx, k); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := s.Add(ctx, synthKey(t, fx.tenantA, fx.userA, 1)); !errors.Is(err, keys.ErrDuplicate) {
		t.Fatalf("same credential id = %v; want ErrDuplicate", err)
	}
	list, err := s.ListActive(ctx, fx.tenantA, fx.userA)
	if err != nil || len(list) != 1 || list[0].ID != k.ID || string(list[0].CredentialID) != string(k.CredentialID) ||
		!list[0].CreatedAt.Equal(k.CreatedAt) || !list[0].Synthetic {
		t.Fatalf("ListActive = %v, %v; want the key", list, err)
	}
	at := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	if err := s.MarkUsed(ctx, fx.tenantA, k.ID, 4, at); err != nil {
		t.Fatalf("MarkUsed: %v", err)
	}
	if err := s.MarkUsed(ctx, fx.tenantA, k.ID, 4, at); !errors.Is(err, keys.ErrInvalidKey) {
		t.Fatalf("MarkUsed same count = %v; want ErrInvalidKey", err)
	}
	if err := s.MarkUsed(ctx, fx.tenantB, k.ID, 9, at); !errors.Is(err, keys.ErrNotFound) {
		t.Fatalf("MarkUsed from another clinic = %v; want ErrNotFound", err)
	}
	list, _ = s.ListActive(ctx, fx.tenantA, fx.userA)
	if list[0].SignCount != 4 || list[0].LastUsedAt == nil || !list[0].LastUsedAt.Equal(at) {
		t.Fatalf("after MarkUsed = %d, %v", list[0].SignCount, list[0].LastUsedAt)
	}
	if other, err := s.ListActive(ctx, fx.tenantB, fx.userA); err != nil || len(other) != 0 {
		t.Fatalf("another clinic read the key: %v, %v", other, err)
	}
	if err := s.Remove(ctx, fx.tenantA, fx.userB, k.ID, at); !errors.Is(err, keys.ErrNotFound) {
		t.Fatalf("Remove by another user = %v; want ErrNotFound", err)
	}
	if err := s.Remove(ctx, fx.tenantA, fx.userA, k.ID, at); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if list, _ := s.ListActive(ctx, fx.tenantA, fx.userA); len(list) != 0 {
		t.Fatal("removed key still listed")
	}
	for i := 0; i < keys.MaxActiveKeys; i++ {
		if err := s.Add(ctx, synthKey(t, fx.tenantA, fx.userA, byte(10+i))); err != nil {
			t.Fatalf("Add %d: %v", i, err)
		}
	}
	if err := s.Add(ctx, synthKey(t, fx.tenantA, fx.userA, 99)); !errors.Is(err, keys.ErrTooManyKeys) {
		t.Fatalf("sixth key = %v; want ErrTooManyKeys", err)
	}
}

func TestAppRoleCannotDeleteKeysOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setup(ctx, t)
	if err := New(fx.pool).Add(ctx, synthKey(t, fx.tenantA, fx.userA, 1)); err != nil {
		t.Fatalf("Add: %v", err)
	}
	conn, err := fx.pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SET ROLE newmill_app`); err != nil {
		t.Skipf("cannot assume role newmill_app: %v", err)
	}
	defer func() { _, _ = conn.Exec(context.WithoutCancel(ctx), `RESET ROLE`) }()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, fx.tenantB); err != nil {
		t.Fatal(err)
	}
	var seen int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM user_keys`).Scan(&seen); err != nil || seen != 0 {
		t.Fatalf("clinic B sees %d of clinic A's keys (%v); want 0", seen, err)
	}
	_, err = tx.Exec(ctx, `DELETE FROM user_keys`)
	var pgErr *pgconn.PgError
	if err == nil || !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("DELETE as newmill_app = %v; want SQLSTATE 42501", err)
	}
}
