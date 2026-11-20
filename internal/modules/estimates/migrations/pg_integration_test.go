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

var estimatesTables = []string{
	"fee_schedule", "billing_identity", "clinician_billing", "client_self_pay",
	"gfe", "gfe_line", "superbill", "superbill_line",
}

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
		t.Fatalf("migrate.Merge(core FS, estimates FS): %v", err)
	}
	return merged
}

func countTables(ctx context.Context, t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_name = ANY($1)`,
		estimatesTables).Scan(&n); err != nil {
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
func setup(ctx context.Context, t *testing.T) (app *pgxpool.Conn, tenantA, tenantB string) {
	t.Helper()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	dropAll(ctx, t, pool)
	t.Cleanup(func() { dropAll(ctx, t, pool) })
	if err := migrate.Up(ctx, pool, mergedFS(t)); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	tenantA, tenantB = newTestUUID(t), newTestUUID(t)
	for _, row := range [][2]string{{tenantA, "SYNTH-estimates-tenant-a"}, {tenantB, "SYNTH-estimates-tenant-b"}} {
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
	return conn, tenantA, tenantB
}

// inTenant runs fn in a transaction on conn with app.tenant_id set. fn
// commits if it wants its rows kept; otherwise they roll back.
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

func TestEstimatesMigrationsUpDownUp(t *testing.T) {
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
	if n := countTables(ctx, t, pool); n != len(estimatesTables) {
		t.Fatalf("%d estimates tables after Up, want %d", n, len(estimatesTables))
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
		t.Errorf("%d estimates tables left after Down", n)
	}
	var fns int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_proc WHERE proname LIKE 'estimates\_%'`).Scan(&fns); err != nil {
		t.Fatal(err)
	}
	if fns != 0 {
		t.Errorf("%d estimates functions left after Down", fns)
	}
	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatalf("migrate.Up again: %v", err)
	}
	if n := countTables(ctx, t, pool); n != len(estimatesTables) {
		t.Errorf("%d estimates tables after Up again", n)
	}
}

const (
	insertGFE = `INSERT INTO gfe (id, tenant_id, client_ref, client_name, client_dob, primary_service, diagnoses, status, synthetic)
		VALUES ($1, $2, $3, 'SYNTH Avery Quill', '1990-04-02', 'Individual therapy, weekly', ARRAY['F41.1'], 'draft', true)`
	insertGFELine = `INSERT INTO gfe_line (tenant_id, gfe_id, position, code, label, units, charge_cents, place_of_service, diag_pointers, synthetic)
		VALUES ($1, $2, $3, '90837', 'Individual therapy, 53+ minutes', 12, 15000, '11', ARRAY[1], true)`
	issueGFE = `UPDATE gfe SET status = 'issued', issued_at = now(), delivery = 'paper',
		doc_sha256 = repeat('a', 64), doc_html = '<p>SYNTH</p>', updated_at = now() WHERE id = $1`
)

func TestEstimatesRowsConstraintsAndGrants(t *testing.T) {
	ctx := context.Background()
	app, tenantA, tenantB := setup(ctx, t)
	client := newTestUUID(t)

	inTenant(ctx, t, app, tenantA, func(tx pgx.Tx) {
		// Fee schedule: one active entry per code and per appointment type.
		apptType := newTestUUID(t)
		fee := `INSERT INTO fee_schedule (tenant_id, appointment_type_id, code, label, price_cents, synthetic)
			VALUES ($1, $2, $3, 'SYNTH session', 15000, true)`
		if err := try(ctx, tx, fee, tenantA, apptType, "90837"); err != nil {
			t.Fatalf("insert fee: %v", err)
		}
		if err := try(ctx, tx, fee, tenantA, nil, "90837"); sqlState(err) != "23505" {
			t.Errorf("second active entry for a code: err = %v, want unique violation", err)
		}
		if err := try(ctx, tx, fee, tenantA, apptType, "90834"); sqlState(err) != "23505" {
			t.Errorf("second active entry for a type: err = %v, want unique violation", err)
		}
		if err := try(ctx, tx, `UPDATE fee_schedule SET active = false WHERE code = '90837'`); err != nil {
			t.Fatalf("retire fee: %v", err)
		}
		if err := try(ctx, tx, fee, tenantA, apptType, "90837"); err != nil {
			t.Errorf("new entry after the old one was retired: %v", err)
		}
		if err := try(ctx, tx, fee, tenantA, nil, "SYNTH"); sqlState(err) != "23514" {
			t.Errorf("bad service code: err = %v, want check violation", err)
		}

		// Billing identity and self-pay flag.
		if err := try(ctx, tx,
			`INSERT INTO billing_identity (tenant_id, legal_name, npi, tin, address_line1, city, state, postal, synthetic)
			 VALUES ($1, 'SYNTH Counseling LLC', '1000000004', '000000001', '1 SYNTH Way', 'Testville', 'ST', '00000', true)`,
			tenantA); err != nil {
			t.Fatalf("insert billing identity: %v", err)
		}
		if err := try(ctx, tx,
			`INSERT INTO client_self_pay (tenant_id, client_ref, self_pay, synthetic) VALUES ($1, $2, true, true)`,
			tenantA, client); err != nil {
			t.Fatalf("insert self-pay flag: %v", err)
		}

		// A draft estimate takes lines; checks hold.
		gfeID := newTestUUID(t)
		if err := try(ctx, tx, insertGFE, gfeID, tenantA, client); err != nil {
			t.Fatalf("insert gfe: %v", err)
		}
		if err := try(ctx, tx, insertGFELine, tenantA, gfeID, 1); err != nil {
			t.Fatalf("insert gfe line: %v", err)
		}
		if err := try(ctx, tx, `UPDATE gfe SET diagnoses = array_fill('F41.1'::text, ARRAY[13]) WHERE id = $1`, gfeID); sqlState(err) != "23514" {
			t.Errorf("13 diagnoses: err = %v, want check violation", err)
		}
		if err := try(ctx, tx,
			`UPDATE gfe SET recur_every = 'week', recur_count = 52, recur_from = '2026-12-01', recur_to = '2027-12-02' WHERE id = $1`,
			gfeID); sqlState(err) != "23514" {
			t.Errorf("recurring scope over 12 months: err = %v, want check violation", err)
		}
		if err := try(ctx, tx,
			`UPDATE gfe SET recur_every = 'week', recur_count = 52, recur_from = '2026-12-01', recur_to = '2027-12-01' WHERE id = $1`,
			gfeID); err != nil {
			t.Errorf("recurring scope of exactly 12 months: %v", err)
		}
		if err := try(ctx, tx, `UPDATE gfe SET status = 'issued' WHERE id = $1`, gfeID); sqlState(err) != "23514" {
			t.Errorf("issued without a time and hash: err = %v, want check violation", err)
		}

		// Issued is final: no edit, no new line; superseding is allowed.
		if err := try(ctx, tx, issueGFE, gfeID); err != nil {
			t.Fatalf("issue gfe: %v", err)
		}
		if err := try(ctx, tx, `UPDATE gfe SET primary_service = 'SYNTH changed' WHERE id = $1`, gfeID); sqlState(err) != "P0001" {
			t.Errorf("edit an issued estimate: err = %v, want the guard's exception", err)
		}
		if err := try(ctx, tx, insertGFELine, tenantA, gfeID, 2); sqlState(err) != "P0001" {
			t.Errorf("add a line to an issued estimate: err = %v, want the guard's exception", err)
		}
		if err := try(ctx, tx, `UPDATE gfe_line SET units = 1 WHERE gfe_id = $1`, gfeID); sqlState(err) != "P0001" {
			t.Errorf("change a line of an issued estimate: err = %v, want the guard's exception", err)
		}
		if err := try(ctx, tx, `UPDATE gfe SET status = 'superseded', primary_service = 'SYNTH x' WHERE id = $1`, gfeID); sqlState(err) != "P0001" {
			t.Errorf("supersede and edit at once: err = %v, want the guard's exception", err)
		}
		if err := try(ctx, tx, `UPDATE gfe SET status = 'superseded', updated_at = now() WHERE id = $1`, gfeID); err != nil {
			t.Errorf("supersede an issued estimate: %v", err)
		}
		if err := try(ctx, tx, `UPDATE gfe SET status = 'issued' WHERE id = $1`, gfeID); sqlState(err) != "P0001" {
			t.Errorf("un-supersede: err = %v, want the guard's exception", err)
		}

		// Superbill: written once, paid no more than charged.
		sbID := newTestUUID(t)
		if err := try(ctx, tx,
			`INSERT INTO superbill (id, tenant_id, client_ref, client_name, client_dob, client_address, period_from, period_to, diagnoses, issued_at, doc_sha256, doc_html, synthetic)
			 VALUES ($1, $2, $3, 'SYNTH Avery Quill', '1990-04-02', '1 SYNTH Lane', '2026-12-01', '2026-12-31', ARRAY['F41.1'], now(), repeat('b', 64), '<p>SYNTH</p>', true)`,
			sbID, tenantA, client); err != nil {
			t.Fatalf("insert superbill: %v", err)
		}
		line := `INSERT INTO superbill_line (tenant_id, superbill_id, position, date_of_service, code, label, units, charge_cents, place_of_service, paid_cents, synthetic)
			VALUES ($1, $2, $3, '2026-12-01', '90837', 'SYNTH session', 1, 15000, '11', $4, true)`
		if err := try(ctx, tx, line, tenantA, sbID, 1, 15000); err != nil {
			t.Fatalf("insert superbill line: %v", err)
		}
		if err := try(ctx, tx, line, tenantA, sbID, 2, 15001); sqlState(err) != "23514" {
			t.Errorf("paid above charge: err = %v, want check violation", err)
		}
		for _, table := range []string{"superbill", "superbill_line"} {
			if err := try(ctx, tx, `UPDATE `+table+` SET synthetic = true`); sqlState(err) != "42501" {
				t.Errorf("UPDATE %s as newmill_app: err = %v, want insufficient privilege", table, err)
			}
		}
		for _, table := range estimatesTables {
			if err := try(ctx, tx, `DELETE FROM `+table); sqlState(err) != "42501" {
				t.Errorf("DELETE FROM %s as newmill_app: err = %v, want insufficient privilege", table, err)
			}
		}
		if err := try(ctx, tx,
			`INSERT INTO client_self_pay (tenant_id, client_ref, self_pay, synthetic) VALUES ($1, $2, true, true)`,
			tenantB, client); sqlState(err) != "42501" {
			t.Errorf("insert for another tenant: err = %v, want row security violation", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
	})

	inTenant(ctx, t, app, tenantB, func(tx pgx.Tx) {
		for _, table := range estimatesTables {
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
		var fees, gfes, lines, sbs int
		if err := tx.QueryRow(ctx,
			`SELECT (SELECT count(*) FROM fee_schedule), (SELECT count(*) FROM gfe), (SELECT count(*) FROM gfe_line), (SELECT count(*) FROM superbill_line)`,
		).Scan(&fees, &gfes, &lines, &sbs); err != nil {
			t.Fatal(err)
		}
		if fees != 2 || gfes != 1 || lines != 1 || sbs != 1 {
			t.Errorf("tenant A sees %d fees, %d estimates, %d lines, %d superbill lines; want 2, 1, 1, 1", fees, gfes, lines, sbs)
		}
	})
}
