package notespg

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
	"newmill-platform/internal/modules/clientrecord/notes"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
)

type fakePool struct{ began int }

func (f *fakePool) Begin(context.Context) (pgx.Tx, error) {
	f.began++
	return nil, errors.New("notespg test: no database")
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
	s, err := New(pool, key(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Insert(context.Background(), notes.Note{ID: "SYNTH"}); !errors.Is(err, notes.ErrInvalid) {
		t.Errorf("Insert bad note = %v; want ErrInvalid", err)
	}
	if _, err := s.ListForClient(context.Background(), "SYNTH", "SYNTH"); !errors.Is(err, notes.ErrInvalid) {
		t.Errorf("ListForClient bad ids = %v; want ErrInvalid", err)
	}
	if pool.began != 0 {
		t.Errorf("refused calls opened %d transactions", pool.began)
	}
	if string(BodyAAD("a", "b", "c")) != "client_notes.body_enc:a:b:c" {
		t.Error("BodyAAD format changed")
	}
}

// liveDB migrates a clean test database with every module's migrations and
// seeds two clinics, a clinician and a client in the first. It skips without
// NEWMILL_TEST_DB_DSN.
func liveDB(t *testing.T) (pool *pgxpool.Pool, tenant, other, author, client string) {
	t.Helper()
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
	tenant, other, author, client = newID(t), newID(t), newID(t), newID(t)
	for _, tn := range []string{tenant, other} {
		if err := tenancy.WithTenant(ctx, pool, tn, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, 'SYNTH-notes', '{}'::jsonb, true)`, tn)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tenancy.WithTenant(ctx, pool, tenant, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, mfa_enabled, synthetic)
			VALUES ($1, $2, 'SYNTH-notes@example.invalid', 'SYNTH Clinician', 'clinician', 'SYNTH-not-a-hash', false, true)`, author, tenant); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO clients (id, tenant_id, legal_name, synthetic) VALUES ($1, $2, 'SYNTH-Client', true)`, client, tenant)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return pool, tenant, other, author, client
}

func TestNotesOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenant, other, author, client := liveDB(t)
	s, err := New(pool, key(t))
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)
	n := notes.Note{ID: newID(t), TenantID: tenant, ClientID: client, AuthorUserID: author, Kind: notes.KindSession,
		SessionDate: day, Body: "SYNTH session note body", CreatedAt: day.Add(10 * time.Hour), Synthetic: true}
	if err := s.Insert(ctx, n); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	orphan := n
	orphan.ID, orphan.Kind, orphan.AmendsNoteID = newID(t), notes.KindAddendum, newID(t)
	if err := s.Insert(ctx, orphan); !errors.Is(err, notes.ErrNotFound) {
		t.Fatalf("orphan addendum = %v; want ErrNotFound", err)
	}
	add := n
	add.ID, add.Kind, add.AmendsNoteID, add.Body, add.CreatedAt = newID(t), notes.KindAddendum, n.ID, "SYNTH addendum", n.CreatedAt.Add(time.Hour)
	if err := s.Insert(ctx, add); err != nil {
		t.Fatalf("addendum: %v", err)
	}
	list, err := s.ListForClient(ctx, tenant, client)
	if err != nil || len(list) != 2 || list[0].Body != n.Body || list[1].AmendsNoteID != n.ID || !list[0].SessionDate.Equal(day) {
		t.Fatalf("ListForClient = %v, %v", list, err)
	}
	if other, err := s.ListForClient(ctx, other, client); err != nil || len(other) != 0 {
		t.Fatalf("another clinic read the notes: %v, %v", other, err)
	}
	// The stored text is sealed.
	var sealed []byte
	if err := tenancy.WithTenant(ctx, pool, tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT body_enc FROM client_notes WHERE id = $1`, n.ID).Scan(&sealed)
	}); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("SYNTH session")) {
		t.Fatal("the note text is stored in the clear")
	}
	// Another key does not open it.
	wrong, _ := New(pool, key(t))
	if _, err := wrong.ListForClient(ctx, tenant, client); err == nil {
		t.Fatal("a note opened under another key")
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
	for _, stmt := range []string{`UPDATE client_notes SET kind = 'session'`, `DELETE FROM client_notes`} {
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
