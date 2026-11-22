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

	"newmill-platform/internal/migrate"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

var paymentsTables = []string{"charges", "payments", "payment_refunds"}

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

func mergedFS(t *testing.T) fs.FS {
	t.Helper()
	merged, err := migrate.Merge(coremigrations.FS, FS)
	if err != nil {
		t.Fatalf("migrate.Merge(core FS, payments FS): %v", err)
	}
	return merged
}

func countTables(ctx context.Context, t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_name = ANY($1)`,
		paymentsTables).Scan(&n); err != nil {
		t.Fatalf("count tables: %v", err)
	}
	return n
}

func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// setup migrates up, adds two synthetic tenants, and returns a connection
// acting as newmill_app.
func setup(ctx context.Context, t *testing.T) (pool *pgxpool.Pool, app *pgxpool.Conn, tenantA, tenantB string) {
	t.Helper()
	pool = testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	dropAll(ctx, t, pool)
	t.Cleanup(func() { dropAll(ctx, t, pool) })
	if err := migrate.Up(ctx, pool, mergedFS(t)); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	tenantA, tenantB = newTestUUID(t), newTestUUID(t)
	for _, row := range [][2]string{{tenantA, "SYNTH-payments-tenant-a"}, {tenantB, "SYNTH-payments-tenant-b"}} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
			row[0], row[1]); err != nil {
			t.Fatalf("insert synthetic tenant: %v", err)
		}
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	t.Cleanup(conn.Release)
	if _, err := conn.Exec(ctx, `SET ROLE newmill_app`); err != nil {
		t.Skipf("cannot assume role newmill_app: %v", err)
	}
	t.Cleanup(func() { _, _ = conn.Exec(context.WithoutCancel(ctx), `RESET ROLE`) })
	return pool, conn, tenantA, tenantB
}

// inTenant runs fn in a transaction on conn with app.tenant_id set, and
// rolls back.
func inTenant(ctx context.Context, t *testing.T, conn *pgxpool.Conn, tenantID string, fn func(tx pgx.Tx)) {
	t.Helper()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenantID); err != nil {
		t.Fatalf("set app.tenant_id: %v", err)
	}
	fn(tx)
}

// try runs one statement under a savepoint and returns its error, so a
// failing statement does not end the transaction.
func try(ctx context.Context, tx pgx.Tx, sql string, args ...any) error {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	if _, err := sp.Exec(ctx, sql, args...); err != nil {
		_ = sp.Rollback(ctx)
		return err
	}
	return sp.Commit(ctx)
}

func TestPaymentsMigrationsUpDownUp(t *testing.T) {
	ctx := context.Background()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	dropAll(ctx, t, pool)
	t.Cleanup(func() { dropAll(ctx, t, pool) })

	merged := mergedFS(t)
	migs, err := migrate.FromFS(merged)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	if n := countTables(ctx, t, pool); n != len(paymentsTables) {
		t.Fatalf("%d payments tables after Up, want %d", n, len(paymentsTables))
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
	if n := countTables(ctx, t, pool); n != 0 {
		t.Errorf("%d payments tables left after Down", n)
	}
	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatalf("migrate.Up again: %v", err)
	}
	if n := countTables(ctx, t, pool); n != len(paymentsTables) {
		t.Errorf("%d payments tables after Up again", n)
	}
}

func TestPaymentsRowsConstraintsAndGrants(t *testing.T) {
	ctx := context.Background()
	_, app, tenantA, tenantB := setup(ctx, t)
	client, appt := newTestUUID(t), newTestUUID(t)

	inTenant(ctx, t, app, tenantA, func(tx pgx.Tx) {
		chargeID, paymentID := newTestUUID(t), newTestUUID(t)
		if err := try(ctx, tx,
			`INSERT INTO charges (id, tenant_id, customer_ref, booking_ref, kind, amount_cents, currency, synthetic)
			 VALUES ($1, $2, $3, $4, 'booking_fee', 15000, 'USD', true)`,
			chargeID, tenantA, client, appt); err != nil {
			t.Fatalf("insert charge: %v", err)
		}
		dupe := `INSERT INTO charges (tenant_id, customer_ref, booking_ref, kind, amount_cents, currency, synthetic)
			 VALUES ($1, $2, $3, 'booking_fee', 15000, 'USD', true)`
		if err := try(ctx, tx, dupe, tenantA, client, appt); sqlState(err) != "23505" {
			t.Errorf("second booking fee for one booking: err = %v, want unique violation", err)
		}
		if err := try(ctx, tx, `UPDATE charges SET voided_at = now() WHERE id = $1`, chargeID); err != nil {
			t.Fatalf("void charge: %v", err)
		}
		if err := try(ctx, tx, dupe, tenantA, client, appt); err != nil {
			t.Errorf("booking fee after the first was voided: %v", err)
		}
		for _, bad := range []struct{ label, sql string }{
			{"zero charge", `INSERT INTO charges (tenant_id, customer_ref, kind, amount_cents, currency, synthetic) VALUES ($1, $2, 'no_show_fee', 0, 'USD', true)`},
			{"negative fee", `INSERT INTO charges (tenant_id, customer_ref, kind, amount_cents, currency, synthetic) VALUES ($1, $2, 'no_show_fee', -100, 'USD', true)`},
			{"other currency", `INSERT INTO charges (tenant_id, customer_ref, kind, amount_cents, currency, synthetic) VALUES ($1, $2, 'no_show_fee', 100, 'EUR', true)`},
			{"cash with processor ref", `INSERT INTO payments (tenant_id, customer_ref, amount_cents, currency, method, status, processor_ref, idempotency_key, synthetic) VALUES ($1, $2, 100, 'USD', 'cash', 'succeeded', 'SYNTH-ref', 'SYNTH-k0', true)`},
		} {
			if err := try(ctx, tx, bad.sql, tenantA, client); sqlState(err) != "23514" {
				t.Errorf("%s: err = %v, want check violation", bad.label, err)
			}
		}
		if err := try(ctx, tx,
			`INSERT INTO charges (tenant_id, customer_ref, kind, amount_cents, currency, synthetic) VALUES ($1, $2, 'adjustment', -500, 'USD', true)`,
			tenantA, client); err != nil {
			t.Errorf("credit adjustment refused: %v", err)
		}

		// Plan v2: a charge on an account alone (a lease), open kinds, a
		// period, and write-offs.
		lease := newTestUUID(t)
		rent := `INSERT INTO charges (tenant_id, account_ref, kind, period, due_on, amount_cents, currency, synthetic)
			 VALUES ($1, $2, 'rent', '2026-12', '2026-12-01', 150000, 'USD', true)`
		if err := try(ctx, tx, rent, tenantA, lease); err != nil {
			t.Errorf("rent on an account: %v", err)
		}
		if err := try(ctx, tx, rent, tenantA, lease); sqlState(err) != "23505" {
			t.Errorf("second rent for one account and month: err = %v, want unique violation", err)
		}
		if err := try(ctx, tx,
			`INSERT INTO charges (tenant_id, account_ref, kind, amount_cents, currency, synthetic) VALUES ($1, $2, 'write_off', -500, 'USD', true)`,
			tenantA, lease); err != nil {
			t.Errorf("write-off refused: %v", err)
		}
		for _, bad := range []struct{ label, sql string }{
			{"no customer and no account", `INSERT INTO charges (tenant_id, booking_ref, kind, amount_cents, currency, synthetic) VALUES ($1, $2, 'fee', 100, 'USD', true)`},
			{"positive write-off", `INSERT INTO charges (tenant_id, account_ref, kind, amount_cents, currency, synthetic) VALUES ($1, $2, 'write_off', 500, 'USD', true)`},
			{"kind not a code", `INSERT INTO charges (tenant_id, account_ref, kind, amount_cents, currency, synthetic) VALUES ($1, $2, 'Rent!', 500, 'USD', true)`},
			{"bad period", `INSERT INTO charges (tenant_id, account_ref, kind, period, amount_cents, currency, synthetic) VALUES ($1, $2, 'rent', '2026-13', 500, 'USD', true)`},
			{"payment from nobody", `INSERT INTO payments (tenant_id, booking_ref, amount_cents, currency, method, status, idempotency_key, synthetic) VALUES ($1, $2, 100, 'USD', 'cash', 'succeeded', 'SYNTH-k9', true)`},
		} {
			if err := try(ctx, tx, bad.sql, tenantA, lease); sqlState(err) != "23514" {
				t.Errorf("%s: err = %v, want check violation", bad.label, err)
			}
		}

		if err := try(ctx, tx,
			`INSERT INTO payments (id, tenant_id, customer_ref, booking_ref, amount_cents, currency, method, status, processor, processor_ref, idempotency_key, synthetic)
			 VALUES ($1, $2, $3, $4, 15000, 'USD', 'card', 'succeeded', 'fake', 'SYNTH-fake-ch-1', 'SYNTH-k1', true)`,
			paymentID, tenantA, client, appt); err != nil {
			t.Fatalf("insert payment: %v", err)
		}
		if err := try(ctx, tx,
			`INSERT INTO payments (tenant_id, customer_ref, amount_cents, currency, method, status, idempotency_key, synthetic)
			 VALUES ($1, $2, 100, 'USD', 'cash', 'succeeded', 'SYNTH-k1', true)`,
			tenantA, client); sqlState(err) != "23505" {
			t.Errorf("reused idempotency key: err = %v, want unique violation", err)
		}
		if err := try(ctx, tx,
			`INSERT INTO payment_refunds (tenant_id, payment_id, amount_cents, refund_ref, idempotency_key, synthetic)
			 VALUES ($1, $2, 5000, 'SYNTH-fake-re-2', 'SYNTH-r1', true)`,
			tenantA, paymentID); err != nil {
			t.Fatalf("insert refund: %v", err)
		}
		if err := try(ctx, tx, `UPDATE payments SET refunded_cents = 5000, status = 'partly_refunded' WHERE id = $1`, paymentID); err != nil {
			t.Errorf("record partial refund: %v", err)
		}
		if err := try(ctx, tx, `UPDATE payments SET refunded_cents = 15001 WHERE id = $1`, paymentID); sqlState(err) != "23514" {
			t.Errorf("refund past the amount: err = %v, want check violation", err)
		}

		for _, table := range paymentsTables {
			if err := try(ctx, tx, `DELETE FROM `+table); sqlState(err) != "42501" {
				t.Errorf("DELETE FROM %s as newmill_app: err = %v, want insufficient privilege", table, err)
			}
		}
		if err := try(ctx, tx, `UPDATE payment_refunds SET amount_cents = 1`); sqlState(err) != "42501" {
			t.Errorf("UPDATE payment_refunds as newmill_app: err = %v, want insufficient privilege", err)
		}
		if err := try(ctx, tx,
			`INSERT INTO charges (tenant_id, customer_ref, kind, amount_cents, currency, synthetic) VALUES ($1, $2, 'no_show_fee', 100, 'USD', true)`,
			tenantB, client); sqlState(err) != "42501" {
			t.Errorf("insert for another tenant: err = %v, want row security violation", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
	})

	inTenant(ctx, t, app, tenantB, func(tx pgx.Tx) {
		for _, table := range paymentsTables {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
				t.Fatalf("count %s: %v", table, err)
			}
			if n != 0 {
				t.Errorf("tenant B sees %d rows of %s", n, table)
			}
		}
	})
	inTenant(ctx, t, app, tenantA, func(tx pgx.Tx) {
		var charges, payments, refunds int
		if err := tx.QueryRow(ctx,
			`SELECT (SELECT count(*) FROM charges), (SELECT count(*) FROM payments), (SELECT count(*) FROM payment_refunds)`,
		).Scan(&charges, &payments, &refunds); err != nil {
			t.Fatal(err)
		}
		if charges != 5 || payments != 1 || refunds != 1 {
			t.Errorf("tenant A sees %d charges, %d payments, %d refunds; want 5, 1, 1", charges, payments, refunds)
		}
	})
}
