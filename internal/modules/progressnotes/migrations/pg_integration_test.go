package migrations

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/migrate"
	clinicalmigrations "newmill-platform/internal/modules/clinical/migrations"
	clientmigrations "newmill-platform/internal/modules/customers/migrations"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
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
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_owner'), EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_app')`,
	).Scan(&ownerOK, &appOK); err != nil {
		t.Fatalf("check roles: %v", err)
	}
	if !ownerOK || !appOK {
		t.Skip("roles newmill_owner and newmill_app are missing; run the dev setup before running integration tests")
	}
}

func reset(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset test database: %v", err)
	}
}

func newUUID(t *testing.T) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("uuid: %v", err)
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

func merged(t *testing.T) fs.FS {
	t.Helper()
	m, err := migrate.Merge(coremigrations.FS, clientmigrations.FS, clinicalmigrations.FS, FS)
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	return m
}

func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// try runs one statement under a savepoint, so a failure does not end the
// transaction.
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

type fixture struct {
	tenantA, tenantB, clientA, authorA, otherA string
}

// seed adds two synthetic clinics, a client and two clinicians in the first,
// as the owner.
func seed(ctx context.Context, t *testing.T, pool *pgxpool.Pool) fixture {
	t.Helper()
	f := fixture{tenantA: newUUID(t), tenantB: newUUID(t), clientA: newUUID(t), authorA: newUUID(t), otherA: newUUID(t)}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	for _, tn := range []string{f.tenantA, f.tenantB} {
		if _, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, 'SYNTH notes clinic', '{}'::jsonb, true)`, tn); err != nil {
			t.Fatalf("insert tenant: %v", err)
		}
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, f.tenantA); err != nil {
		t.Fatal(err)
	}
	for i, u := range []string{f.authorA, f.otherA} {
		email := []string{"synth.author@example.invalid", "synth.other@example.invalid"}[i]
		if _, err := tx.Exec(ctx, `INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, synthetic)
			VALUES ($1, $2, $3, 'SYNTH Clinician', 'clinician', 'SYNTH-not-a-hash', true)`, u, f.tenantA, email); err != nil {
			t.Fatalf("insert user: %v", err)
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO clients (id, tenant_id, legal_name, status, created_at, updated_at, synthetic)
		VALUES ($1, $2, 'SYNTH Client', 'active', now(), now(), true)`, f.clientA, f.tenantA); err != nil {
		t.Fatalf("insert client: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return f
}

// asApp runs fn in a transaction as newmill_app in tenant, then rolls back
// unless fn commits.
func asApp(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenant string, fn func(tx pgx.Tx)) {
	t.Helper()
	conn, err := pool.Acquire(ctx)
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
	if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenant); err != nil {
		t.Fatal(err)
	}
	fn(tx)
}

func setup(ctx context.Context, t *testing.T) (*pgxpool.Pool, fixture) {
	t.Helper()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	reset(ctx, t, pool)
	t.Cleanup(func() { reset(ctx, t, pool) })
	if err := migrate.Up(ctx, pool, merged(t)); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	return pool, seed(ctx, t, pool)
}

const insertLegacyNote = `INSERT INTO client_notes
	(id, tenant_id, client_id, author_user_id, kind, amends_note_id, session_date, body_enc, created_at, synthetic)
	VALUES ($1, $2, $3, $4, 'session', NULL, $5, $6, $7, true)`

func TestClientNotesStayInsertOnly(t *testing.T) {
	ctx := context.Background()
	pool, f := setup(ctx, t)
	created := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	id := newUUID(t)
	asApp(ctx, t, pool, f.tenantA, func(tx pgx.Tx) {
		if err := try(ctx, tx, insertLegacyNote, id, f.tenantA, f.clientA, f.authorA, created, []byte("SYNTH-sealed"), created); err != nil {
			t.Fatalf("legacy insert: %v", err)
		}
		if err := try(ctx, tx, `UPDATE client_notes SET body_enc = $2 WHERE id = $1`, id, []byte("SYNTH-changed")); sqlState(err) != "42501" {
			t.Errorf("update a note: err = %v, want insufficient privilege", err)
		}
		if err := try(ctx, tx, `DELETE FROM client_notes WHERE id = $1`, id); sqlState(err) != "42501" {
			t.Errorf("delete a note: err = %v, want insufficient privilege", err)
		}
	})
}

const insertDraft = `INSERT INTO progress_note_drafts
	(id, tenant_id, client_id, author_user_id, kind, format, session_date, body_enc, created_at, synthetic)
	VALUES ($1, $2, $3, $4, 'session', 'soap', $5::timestamptz::date, $6, $5::timestamptz, true)`

func TestDraftsChangeOnlyWhileOpen(t *testing.T) {
	ctx := context.Background()
	pool, f := setup(ctx, t)
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	asApp(ctx, t, pool, f.tenantA, func(tx pgx.Tx) {
		draft, gone := newUUID(t), newUUID(t)
		for _, id := range []string{draft, gone} {
			if err := try(ctx, tx, insertDraft, id, f.tenantA, f.clientA, f.authorA, now, []byte("SYNTH-sealed")); err != nil {
				t.Fatalf("insert draft: %v", err)
			}
		}
		if err := try(ctx, tx, `UPDATE progress_note_drafts SET body_enc = $2, format = 'dap', updated_at = $3 WHERE id = $1`, draft, []byte("SYNTH-edit"), now); err != nil {
			t.Errorf("edit a draft: %v", err)
		}
		if err := try(ctx, tx, `UPDATE progress_note_drafts SET author_user_id = $2 WHERE id = $1`, draft, f.otherA); sqlState(err) != "P0001" {
			t.Errorf("move a draft to another author: err = %v, want P0001", err)
		}
		if err := try(ctx, tx, `UPDATE progress_note_drafts SET signed_at = $2 WHERE id = $1`, draft, now); sqlState(err) != "23514" {
			t.Errorf("signed with no note: err = %v, want check violation", err)
		}
		// Signing: the final note goes into client_notes, then the draft is
		// closed with its text emptied.
		if err := try(ctx, tx, insertLegacyNote, draft, f.tenantA, f.clientA, f.authorA, now, []byte("SYNTH-final"), now); err != nil {
			t.Fatalf("insert final note: %v", err)
		}
		if err := try(ctx, tx, `UPDATE progress_note_drafts SET signed_at = $2, signed_note_id = $1 WHERE id = $1`, draft, now); sqlState(err) != "23514" {
			t.Errorf("signed draft keeping its text: err = %v, want check violation", err)
		}
		if err := try(ctx, tx, `UPDATE progress_note_drafts SET signed_at = $2, signed_note_id = $1, body_enc = '' WHERE id = $1`, draft, now); err != nil {
			t.Fatalf("close a signed draft: %v", err)
		}
		if err := try(ctx, tx, `UPDATE progress_note_drafts SET format = 'free' WHERE id = $1`, draft); sqlState(err) != "P0001" {
			t.Errorf("edit after signing: err = %v, want P0001", err)
		}
		if err := try(ctx, tx, `UPDATE progress_note_drafts SET discarded_at = $2, body_enc = '' WHERE id = $1`, gone, now); err != nil {
			t.Errorf("discard a draft: %v", err)
		}
		if err := try(ctx, tx, `UPDATE progress_note_drafts SET discarded_at = NULL WHERE id = $1`, gone); sqlState(err) != "P0001" {
			t.Errorf("reopen a discarded draft: err = %v, want P0001", err)
		}
		if err := try(ctx, tx, `DELETE FROM progress_note_drafts WHERE id = $1`, gone); sqlState(err) != "42501" {
			t.Errorf("delete a draft: err = %v, want insufficient privilege", err)
		}
		if err := try(ctx, tx, `INSERT INTO progress_note_drafts
			(id, tenant_id, client_id, author_user_id, kind, amends_note_id, format, session_date, body_enc, created_at, synthetic)
			VALUES ($1, $2, $3, $4, 'addendum', $5, 'free', $6::timestamptz::date, $7, $6::timestamptz, true)`,
			newUUID(t), f.tenantA, f.clientA, f.authorA, gone, now, []byte("x")); sqlState(err) != "23503" {
			t.Errorf("addendum naming a draft: err = %v, want foreign key violation", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	})
	asApp(ctx, t, pool, f.tenantB, func(tx pgx.Tx) {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM progress_note_drafts`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("another clinic sees %d drafts", n)
		}
	})
}

func TestPsychotherapyNotesAppendOnly(t *testing.T) {
	ctx := context.Background()
	pool, f := setup(ctx, t)
	now := time.Date(2026, 11, 20, 11, 0, 0, 0, time.UTC)
	id := newUUID(t)
	asApp(ctx, t, pool, f.tenantA, func(tx pgx.Tx) {
		if err := try(ctx, tx, `INSERT INTO psychotherapy_notes
			(id, tenant_id, client_id, author_user_id, kind, session_date, dek_enc, body_enc, created_at, synthetic)
			VALUES ($1, $2, $3, $4, 'note', $5::timestamptz::date, $6, $7, $5::timestamptz, true)`,
			id, f.tenantA, f.clientA, f.authorA, now, []byte("SYNTH-dek"), []byte("SYNTH-body")); err != nil {
			t.Fatalf("insert: %v", err)
		}
		if err := try(ctx, tx, `INSERT INTO psychotherapy_notes
			(id, tenant_id, client_id, author_user_id, kind, session_date, dek_enc, body_enc, created_at, synthetic)
			VALUES ($1, $2, $3, $4, 'addendum', $5::timestamptz::date, $6, $7, $5::timestamptz, true)`,
			newUUID(t), f.tenantA, f.clientA, f.authorA, now, []byte("d"), []byte("b")); sqlState(err) != "23514" {
			t.Errorf("addendum naming no note: err = %v, want check violation", err)
		}
		if err := try(ctx, tx, `UPDATE psychotherapy_notes SET body_enc = $2 WHERE id = $1`, id, []byte("x")); sqlState(err) != "42501" {
			t.Errorf("update as newmill_app: err = %v, want insufficient privilege", err)
		}
		if err := try(ctx, tx, `DELETE FROM psychotherapy_notes WHERE id = $1`, id); sqlState(err) != "42501" {
			t.Errorf("delete as newmill_app: err = %v, want insufficient privilege", err)
		}
		if err := try(ctx, tx, `INSERT INTO psychotherapy_notes
			(id, tenant_id, client_id, author_user_id, kind, session_date, dek_enc, body_enc, created_at, synthetic)
			VALUES ($1, $2, $3, $4, 'note', $5::timestamptz::date, $6, $7, $5::timestamptz, true)`,
			newUUID(t), f.tenantB, f.clientA, f.authorA, now, []byte("d"), []byte("b")); sqlState(err) != "42501" {
			t.Errorf("insert for another clinic: err = %v, want row security violation", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	})
	asApp(ctx, t, pool, f.tenantB, func(tx pgx.Tx) {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM psychotherapy_notes`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("another clinic sees %d psychotherapy notes", n)
		}
	})
}

func TestDownUp(t *testing.T) {
	ctx := context.Background()
	pool, f := setup(ctx, t)
	now := time.Date(2026, 11, 18, 8, 0, 0, 0, time.UTC)
	asApp(ctx, t, pool, f.tenantA, func(tx pgx.Tx) {
		if err := try(ctx, tx, insertDraft, newUUID(t), f.tenantA, f.clientA, f.authorA, now, []byte("SYNTH-sealed")); err != nil {
			t.Fatalf("insert draft: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	})
	all := merged(t)
	for i := 0; i < 2; i++ {
		if ok, err := migrate.Down(ctx, pool, all); err != nil || !ok {
			t.Fatalf("Down %d: %v, %v", i, ok, err)
		}
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables
		WHERE table_name IN ('progress_note_drafts', 'psychotherapy_notes')`).Scan(&n); err != nil || n != 0 {
		t.Errorf("tables after Down: %d, %v", n, err)
	}
	if err := migrate.Up(ctx, pool, all); err != nil {
		t.Fatalf("Up again: %v", err)
	}
}
