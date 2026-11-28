package pguploads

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
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	"newmill-platform/internal/uploads"
	"newmill-platform/server/migrations"
)

func TestUploadsOverPostgres(t *testing.T) {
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
	tech, _ := ids.NewUUID()
	for _, tn := range []string{a, b} {
		if err := tenancy.WithTenant(ctx, pool, tn, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, 'SYNTH-uploads', '{}'::jsonb, true)`, tn)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	// 0016: a maintenance tech is a user the table accepts.
	if err := tenancy.WithTenant(ctx, pool, a, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, mfa_enabled, synthetic)
			VALUES ($1, $2, 'synth.tech@example.test', 'SYNTH Tech', 'maintenance_tech', 'SYNTH-not-a-hash', true, true)`, tech, a)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	s := New(pool)
	id, _ := ids.NewUUID()
	at := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	r := uploads.Record{File: uploads.File{ID: id, TenantID: a, Module: "property", Kind: "request_photo", Ref: "SYNTH-req",
		ContentType: "image/jpeg", SHA256: "0000000000000000000000000000000000000000000000000000000000000000", CreatedBy: tech,
		Size: 3 << 20, CreatedAt: at, Synthetic: true}, Status: uploads.StatusPending}
	if err := s.Create(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := s.Advance(ctx, a, id, 2); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, a, id)
	if err != nil || got.NextChunk != 2 || got.Size != r.Size || got.CreatedBy != tech || got.Status != uploads.StatusPending {
		t.Fatalf("get = %+v, %v", got, err)
	}
	if _, err := s.Get(ctx, b, id); !errors.Is(err, uploads.ErrNotFound) {
		t.Fatalf("another clinic read it: %v", err)
	}
	if stale, err := s.Stale(ctx, a, at.Add(time.Hour)); err != nil || len(stale) != 1 || stale[0] != id {
		t.Fatalf("stale = %v, %v", stale, err)
	}
	if err := s.SetStatus(ctx, a, id, uploads.StatusComplete, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus(ctx, a, id, uploads.StatusAbandoned, at.Add(time.Minute)); !errors.Is(err, uploads.ErrNotFound) {
		t.Fatalf("a closed upload changed again: %v", err)
	}
	if err := s.Advance(ctx, a, id, 3); !errors.Is(err, uploads.ErrNotFound) {
		t.Fatalf("a closed upload advanced: %v", err)
	}

	if err := s.Erase(ctx, a, id, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Get(ctx, a, id); err != nil || got.Status != uploads.StatusErased || got.Ref != "" || got.SHA256 != "" {
		t.Fatalf("after erase = %+v, %v", got, err)
	}
	if err := s.Erase(ctx, a, id, at.Add(time.Hour)); !errors.Is(err, uploads.ErrNotFound) {
		t.Fatalf("erasing twice in the store = %v", err)
	}

	// A server-made file has no user.
	sealed, _ := ids.NewUUID()
	if err := s.Create(ctx, uploads.Record{File: uploads.File{ID: sealed, TenantID: a, Module: "property", Kind: "x", Ref: "SYNTH-ref",
		ContentType: "application/pdf", SHA256: "00", Size: 1, CreatedAt: at, Synthetic: true}, Status: uploads.StatusPending}); err != nil {
		t.Fatalf("server-made row: %v", err)
	}
	if got, err := s.Get(ctx, a, sealed); err != nil || got.CreatedBy != "" {
		t.Fatalf("server-made row = %+v, %v", got, err)
	}

	if got, err := s.ByRef(ctx, a, "property", "x", "SYNTH-ref"); err != nil || len(got) != 1 || got[0] != sealed {
		t.Fatalf("by ref = %v, %v", got, err)
	}

	// The app role cannot delete an upload's row.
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
	_, err = conn.Exec(ctx, `DELETE FROM uploads WHERE id = $1`, id)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("app role DELETE = %v, want 42501", err)
	}
}
