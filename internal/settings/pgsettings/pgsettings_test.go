package pgsettings

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	"newmill-platform/server/migrations"
)

func TestSettingsOverPostgres(t *testing.T) {
	ctx := context.Background()
	dsn := os.Getenv("NEWMILL_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("NEWMILL_TEST_DB_DSN is not set; skipping PostgreSQL integration test")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("NEWMILL_TEST_DB_DSN could not be parsed")
	}
	defer pool.Close()
	lock, _ := pool.Acquire(ctx)
	defer lock.Release()
	if _, err := lock.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, testdb.LockKey); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = lock.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, testdb.LockKey)
	}()
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = testdb.Reset(context.WithoutCancel(ctx), pool) }()
	if err := migrate.Up(ctx, pool, migrations.FS); err != nil {
		t.Fatal(err)
	}
	a, _ := ids.NewUUID()
	b, _ := ids.NewUUID()
	for _, tn := range []string{a, b} {
		if err := tenancy.WithTenant(ctx, pool, tn, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, 'SYNTH-settings', '{}'::jsonb, true)`, tn)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	s := New(pool)
	now := time.Now()
	if err := s.Put(ctx, a, "notes.style", "soap", "", now); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, a, "notes.style", "dap", "", now); err != nil {
		t.Fatal(err)
	}
	vals, err := s.Values(ctx, a)
	if err != nil || vals["notes.style"] != "dap" {
		t.Fatalf("values = %v, %v", vals, err)
	}
	if other, _ := s.Values(ctx, b); len(other) != 0 {
		t.Fatal("another clinic read the settings")
	}
	var _ settings.Store = s
}
