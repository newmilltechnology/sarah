package psynotespg

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/allmigrations"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/progressnotes/psynotes"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
)

type fakePool struct{ began int }

func (f *fakePool) Begin(context.Context) (pgx.Tx, error) {
	f.began++
	return nil, errors.New("psynotespg test: no database")
}

func key(t *testing.T) []byte {
	t.Helper()
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		t.Fatal("random key")
	}
	return k
}

func newID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestBadInputRefusedBeforeAnyQuery(t *testing.T) {
	pool := &fakePool{}
	if _, err := New(pool, []byte("short")); err == nil {
		t.Fatal("New with a short key succeeded")
	}
	if _, err := New(nil, key(t)); err == nil {
		t.Fatal("New without a pool succeeded")
	}
	s, err := New(pool, key(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Insert(context.Background(), psynotes.Note{ID: "SYNTH"}); !errors.Is(err, psynotes.ErrInvalid) {
		t.Errorf("Insert bad note = %v; want ErrInvalid", err)
	}
	id := newID(t)
	if _, err := s.ListForAuthor(context.Background(), id, id, "SYNTH"); !errors.Is(err, psynotes.ErrInvalid) {
		t.Errorf("ListForAuthor bad ids = %v; want ErrInvalid", err)
	}
	if pool.began != 0 {
		t.Errorf("refused calls opened %d transactions", pool.began)
	}
}

func TestPsychotherapyNotesOverPostgres(t *testing.T) {
	ctx := context.Background()
	dsn := os.Getenv("NEWMILL_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("NEWMILL_TEST_DB_DSN is not set; skipping PostgreSQL integration test")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("NEWMILL_TEST_DB_DSN could not be parsed as a connection string")
	}
	t.Cleanup(pool.Close)
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, testdb.LockKey); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, testdb.LockKey)
		conn.Release()
	})
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset: %v", err)
	}
	t.Cleanup(func() { _ = testdb.Reset(context.WithoutCancel(ctx), pool) })
	merged, err := allmigrations.FS()
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	tenant, other, author, colleague, client := newID(t), newID(t), newID(t), newID(t), newID(t)
	for _, tn := range []string{tenant, other} {
		if err := tenancy.WithTenant(ctx, pool, tn, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, 'SYNTH-psy', '{}'::jsonb, true)`, tn)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tenancy.WithTenant(ctx, pool, tenant, func(ctx context.Context, tx pgx.Tx) error {
		for i, u := range []string{author, colleague} {
			if _, err := tx.Exec(ctx, `INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, mfa_enabled, synthetic)
				VALUES ($1, $2, $3, 'SYNTH Clinician', 'clinician', 'SYNTH-not-a-hash', false, true)`,
				u, tenant, []string{"SYNTH-psy-a@example.invalid", "SYNTH-psy-b@example.invalid"}[i]); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `INSERT INTO clients (id, tenant_id, legal_name, synthetic) VALUES ($1, $2, 'SYNTH-Client', true)`, client, tenant)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	kek := key(t)
	s, err := New(pool, kek)
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)
	appt := newID(t)
	n := psynotes.Note{ID: newID(t), TenantID: tenant, ClientID: client, AuthorUserID: author, Kind: psynotes.KindNote,
		AppointmentID: appt, SessionDate: day, Body: "SYNTH private session impressions", CreatedAt: day.Add(10 * time.Hour), Synthetic: true}
	if err := s.Insert(ctx, n); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if err := s.Insert(ctx, n); !errors.Is(err, psynotes.ErrDuplicate) {
		t.Errorf("duplicate = %v", err)
	}
	// A colleague cannot amend the author's note.
	theirs := n
	theirs.ID, theirs.Kind, theirs.AmendsNoteID, theirs.AuthorUserID, theirs.AppointmentID = newID(t), psynotes.KindAddendum, n.ID, colleague, ""
	if err := s.Insert(ctx, theirs); !errors.Is(err, psynotes.ErrNotFound) {
		t.Errorf("colleague addendum = %v; want ErrNotFound", err)
	}
	add := n
	add.ID, add.Kind, add.AmendsNoteID, add.AppointmentID, add.Body, add.CreatedAt =
		newID(t), psynotes.KindAddendum, n.ID, "", "SYNTH later thought", n.CreatedAt.Add(time.Hour)
	if err := s.Insert(ctx, add); err != nil {
		t.Fatalf("addendum: %v", err)
	}
	list, err := s.ListForAuthor(ctx, tenant, client, author)
	if err != nil || len(list) != 2 || list[0].Body != n.Body || list[0].AppointmentID != appt ||
		list[1].AmendsNoteID != n.ID || list[1].Body != add.Body || !list[0].SessionDate.Equal(day) {
		t.Fatalf("ListForAuthor = %v, %v", list, err)
	}
	if l, err := s.ListForAuthor(ctx, tenant, client, colleague); err != nil || len(l) != 0 {
		t.Errorf("colleague sees %d notes, %v", len(l), err)
	}
	if l, err := s.ListForAuthor(ctx, other, client, author); err != nil || len(l) != 0 {
		t.Errorf("another clinic sees %d notes, %v", len(l), err)
	}

	// Both the body and the data key are sealed, and the body does not
	// open under another key.
	var dek, body []byte
	if err := tenancy.WithTenant(ctx, pool, tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT dek_enc, body_enc FROM psychotherapy_notes WHERE id = $1`, n.ID).Scan(&dek, &body)
	}); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(body, []byte("SYNTH private")) || len(dek) <= 32 {
		t.Fatal("a psychotherapy note is not sealed")
	}
	wrong, _ := New(pool, key(t))
	if _, err := wrong.ListForAuthor(ctx, tenant, client, author); err == nil {
		t.Fatal("a note opened under another key")
	}
	// A sealed body moved onto another note's row does not open.
	if err := tenancy.WithTenant(ctx, pool, tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE psychotherapy_notes SET dek_enc = $1, body_enc = $2 WHERE id = $3`, dek, body, add.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListForAuthor(ctx, tenant, client, author); err == nil {
		t.Fatal("a sealed note opened on another note's row")
	}

	// The app role may not change or delete a note.
	c2, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Release()
	if _, err := c2.Exec(ctx, `SET ROLE newmill_app`); err != nil {
		t.Skipf("cannot assume role newmill_app: %v", err)
	}
	defer func() { _, _ = c2.Exec(context.WithoutCancel(ctx), `RESET ROLE`) }()
	for _, stmt := range []string{`UPDATE psychotherapy_notes SET kind = 'note'`, `DELETE FROM psychotherapy_notes`} {
		tx, err := c2.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenant)
		_, err = tx.Exec(ctx, stmt)
		_ = tx.Rollback(ctx)
		var pgErr *pgconn.PgError
		if err == nil || !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Errorf("%s as newmill_app = %v; want SQLSTATE 42501", stmt, err)
		}
	}
}
