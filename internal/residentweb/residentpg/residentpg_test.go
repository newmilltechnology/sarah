package residentpg

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/residentweb"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	"newmill-platform/server/migrations"
)

func TestResidentStoreOverPostgres(t *testing.T) {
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
			_, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, 'SYNTH-residents', '{}'::jsonb, true)`, tn)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	s := New(pool)
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	c1, _ := ids.NewUUID()
	c2, _ := ids.NewUUID()
	put := func(id string, at time.Time) {
		if err := s.PutCode(ctx, residentweb.Code{ID: id, TenantID: a, ResidentID: "SYNTH-res", HMAC: "SYNTH-mac-" + id,
			CreatedAt: at, ExpiresAt: at.Add(10 * time.Minute), Synthetic: true}); err != nil {
			t.Fatal(err)
		}
	}
	put(c1, now)
	put(c2, now.Add(time.Minute))
	live, err := s.LiveCode(ctx, a, "SYNTH-res", now.Add(2*time.Minute))
	if err != nil || live.ID != c2 {
		t.Fatalf("live = %+v, %v (the first code must be closed by the second)", live, err)
	}
	if _, err := s.LiveCode(ctx, b, "SYNTH-res", now); !errors.Is(err, residentweb.ErrNotFound) {
		t.Fatal("another tenant saw the code")
	}
	if _, err := s.LiveCode(ctx, a, "SYNTH-res", now.Add(12*time.Minute)); !errors.Is(err, residentweb.ErrNotFound) {
		t.Fatal("an expired code is live")
	}
	if n, err := s.Attempt(ctx, a, c2); n != 1 || err != nil {
		t.Fatalf("attempt = %d, %v", n, err)
	}
	if n, _ := s.CodesSince(ctx, a, "SYNTH-res", now); n != 2 {
		t.Fatalf("codes since = %d", n)
	}
	if err := s.UseCode(ctx, a, c2, now); err != nil {
		t.Fatal(err)
	}
	if err := s.UseCode(ctx, a, c2, now); !errors.Is(err, residentweb.ErrNotFound) {
		t.Fatal("a code was used twice")
	}
	sid, _ := ids.NewUUID()
	if err := s.StartSession(ctx, residentweb.Session{ID: sid, TenantID: a, ResidentID: "SYNTH-res", TokenSHA256: "SYNTH-hash",
		CreatedAt: now, LastSeenAt: now, Synthetic: true}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Session(ctx, a, "SYNTH-hash"); err != nil || got.ID != sid {
		t.Fatalf("session = %+v, %v", got, err)
	}
	if err := s.TouchSession(ctx, a, sid, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.EndSession(ctx, a, sid, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Session(ctx, a, "SYNTH-hash"); !errors.Is(err, residentweb.ErrNotFound) {
		t.Fatal("an ended session is live")
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	defer func() { _, _ = conn.Exec(context.WithoutCancel(ctx), `RESET ROLE`) }()
	if _, err := conn.Exec(ctx, `SET ROLE newmill_app`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `SELECT set_config('app.tenant_id', $1, false)`, a); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{`DELETE FROM resident_codes`, `DELETE FROM resident_sessions`} {
		_, err := conn.Exec(ctx, stmt)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("%s as app = %v, want 42501", stmt, err)
		}
	}
}
