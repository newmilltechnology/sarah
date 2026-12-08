package customerpg

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/customerweb"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	"newmill-platform/server/migrations"
)

func TestCustomerStoreOverPostgres(t *testing.T) {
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
			_, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, 'SYNTH-customers', '{}'::jsonb, true)`, tn)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	s := New(pool)
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	c1, _ := ids.NewUUID()
	c2, _ := ids.NewUUID()
	put := func(id string, at time.Time) {
		if err := s.PutCode(ctx, customerweb.Code{ID: id, TenantID: a, CustomerID: "SYNTH-cust", HMAC: "SYNTH-mac-" + id,
			CreatedAt: at, ExpiresAt: at.Add(10 * time.Minute), Synthetic: true}); err != nil {
			t.Fatal(err)
		}
	}
	put(c1, now)
	put(c2, now.Add(time.Minute))
	live, err := s.LiveCode(ctx, a, "SYNTH-cust", now.Add(2*time.Minute))
	if err != nil || live.ID != c2 {
		t.Fatalf("live = %+v, %v (the first code must be closed by the second)", live, err)
	}
	if _, err := s.LiveCode(ctx, b, "SYNTH-cust", now); !errors.Is(err, customerweb.ErrNotFound) {
		t.Fatal("another tenant saw the code")
	}
	if _, err := s.LiveCode(ctx, a, "SYNTH-cust", now.Add(12*time.Minute)); !errors.Is(err, customerweb.ErrNotFound) {
		t.Fatal("an expired code is live")
	}
	if n, err := s.Attempt(ctx, a, c2); n != 1 || err != nil {
		t.Fatalf("attempt = %d, %v", n, err)
	}
	if n, _ := s.CodesSince(ctx, a, "SYNTH-cust", now); n != 2 {
		t.Fatalf("codes since = %d", n)
	}
	if err := s.UseCode(ctx, a, c2, now); err != nil {
		t.Fatal(err)
	}
	if err := s.UseCode(ctx, a, c2, now); !errors.Is(err, customerweb.ErrNotFound) {
		t.Fatal("a code was used twice")
	}
	sid, _ := ids.NewUUID()
	if err := s.StartSession(ctx, customerweb.Session{ID: sid, TenantID: a, CustomerID: "SYNTH-cust", TokenSHA256: "SYNTH-hash",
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
	if _, err := s.Session(ctx, a, "SYNTH-hash"); !errors.Is(err, customerweb.ErrNotFound) {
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
	for _, stmt := range []string{`DELETE FROM customer_codes`, `DELETE FROM customer_sessions`} {
		_, err := conn.Exec(ctx, stmt)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("%s as app = %v, want 42501", stmt, err)
		}
	}
}

// TestMigration0022UpDownUp: 0022_customer_signin renames the resident
// tables and columns to the customer ones and back, keeping RLS, the
// grants (no DELETE) and the live index: it goes up, down and up.
func TestMigration0022UpDownUp(t *testing.T) {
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

	tables := func() (map[string]bool, map[string]bool, map[string]bool) {
		tbl, cols, idx := map[string]bool{}, map[string]bool{}, map[string]bool{}
		rows, err := pool.Query(ctx, `SELECT table_name, column_name FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name IN
			('customer_codes', 'customer_sessions', 'resident_codes', 'resident_sessions')`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var tb, col string
			if err := rows.Scan(&tb, &col); err != nil {
				t.Fatal(err)
			}
			tbl[tb] = true
			cols[tb+"."+col] = true
		}
		rows.Close()
		rows, err = pool.Query(ctx, `SELECT indexname FROM pg_indexes WHERE schemaname = 'public' AND indexname = 'customer_codes_live'`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			idx[name] = true
		}
		rows.Close()
		return tbl, cols, idx
	}
	rlsAndGrants := func() {
		var rls string
		if err := pool.QueryRow(ctx, `SELECT relforcerowsecurity::text FROM pg_class WHERE relname = 'customer_codes'`).Scan(&rls); err != nil {
			t.Fatal(err)
		}
		if rls != "true" {
			t.Fatal("customer_codes does not force row level security")
		}
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.role_table_grants
			WHERE table_name = 'customer_codes' AND grantee = 'newmill_app' AND privilege_type = 'DELETE'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatal("newmill_app may delete from customer_codes")
		}
	}

	if err := migrate.Up(ctx, pool, migrations.FS); err != nil {
		t.Fatal(err)
	}
	tbl, cols, idx := tables()
	if !tbl["customer_codes"] || !tbl["customer_sessions"] || tbl["resident_codes"] || tbl["resident_sessions"] {
		t.Fatalf("after up: tables = %v", tbl)
	}
	if !cols["customer_codes.customer_id"] || !cols["customer_sessions.customer_id"] || cols["customer_codes.resident_id"] {
		t.Fatalf("after up: columns = %v", cols)
	}
	if !idx["customer_codes_live"] {
		t.Fatal("the live index was not renamed with the table")
	}
	rlsAndGrants()

	// Down past the migrations after 0022 (0023, the suite roles), then
	// 0022 itself.
	for i := 0; i < 2; i++ {
		ok, err := migrate.Down(ctx, pool, migrations.FS)
		if err != nil || !ok {
			t.Fatalf("down %d = %v, %v", i, ok, err)
		}
	}
	tbl, cols, _ = tables()
	if tbl["customer_codes"] || tbl["customer_sessions"] || !tbl["resident_codes"] || !tbl["resident_sessions"] {
		t.Fatalf("after down: tables = %v", tbl)
	}
	if !cols["resident_codes.resident_id"] || !cols["resident_sessions.resident_id"] {
		t.Fatalf("after down: columns = %v", cols)
	}

	if err := migrate.Up(ctx, pool, migrations.FS); err != nil {
		t.Fatalf("up again: %v", err)
	}
	tbl, cols, idx = tables()
	if !tbl["customer_codes"] || !tbl["customer_sessions"] || !cols["customer_codes.customer_id"] || !idx["customer_codes_live"] {
		t.Fatalf("after up again: tables = %v, columns = %v, index = %v", tbl, cols, idx)
	}
	rlsAndGrants()

	// No real data existed to move: the renamed tables start empty, and the
	// store works over them.
	s := New(pool)
	tn, _ := ids.NewUUID()
	if err := tenancy.WithTenant(ctx, pool, tn, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, 'SYNTH-rename', '{}'::jsonb, true)`, tn)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	id, _ := ids.NewUUID()
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	if err := s.PutCode(ctx, customerweb.Code{ID: id, TenantID: tn, CustomerID: "SYNTH-cust", HMAC: "SYNTH-mac",
		CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute), Synthetic: true}); err != nil {
		t.Fatal(err)
	}
	if live, err := s.LiveCode(ctx, tn, "SYNTH-cust", now); err != nil || live.ID != id {
		t.Fatalf("live after re-up = %+v, %v", live, err)
	}
}
