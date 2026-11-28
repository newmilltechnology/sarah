package docpg

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/documents"
	docmigrations "newmill-platform/internal/modules/documents/migrations"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

var synthNow = time.Date(2026, 11, 23, 16, 0, 0, 0, time.UTC)

const synthSHA = "0000000000000000000000000000000000000000000000000000000000000001"

func newID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

type env struct {
	store            *Store
	owner            *pgxpool.Pool
	tenantA, tenantB string
	admin, adminB    string
}

func addUser(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenant, id, role string) {
	t.Helper()
	if err := tenancy.WithTenant(ctx, pool, tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, synthetic)
			VALUES ($1::uuid, $2::uuid, 'synth-'||$1||'@example.invalid', 'SYNTH user', $3, 'SYNTH-unusable-hash', true)`, id, tenant, role)
		return err
	}); err != nil {
		t.Fatalf("insert synthetic user: %v", err)
	}
}

// setup locks and resets the test database, applies core and this module,
// adds two synthetic tenants with an admin each, and returns a Store on a
// pool acting as newmill_app.
func setup(ctx context.Context, t *testing.T) env {
	t.Helper()
	dsn := os.Getenv("NEWMILL_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("NEWMILL_TEST_DB_DSN is not set; skipping PostgreSQL integration test")
	}
	owner, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("NEWMILL_TEST_DB_DSN could not be parsed as a connection string")
	}
	t.Cleanup(owner.Close)
	if err := owner.Ping(ctx); err != nil {
		t.Fatalf("ping test database: %v", err)
	}
	lock, err := owner.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire lock connection: %v", err)
	}
	if _, err := lock.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, testdb.LockKey); err != nil {
		lock.Release()
		t.Fatalf("acquire test lock: %v", err)
	}
	t.Cleanup(func() {
		_, _ = lock.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, testdb.LockKey)
		lock.Release()
	})
	var ok bool
	if err := owner.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_app')`).Scan(&ok); err != nil || !ok {
		t.Skip("role newmill_app is missing; run the dev setup before running integration tests")
	}
	if err := testdb.Reset(ctx, owner); err != nil {
		t.Fatalf("reset test database: %v", err)
	}
	t.Cleanup(func() { _ = testdb.Reset(context.WithoutCancel(ctx), owner) })
	merged, err := migrate.Merge(coremigrations.FS, docmigrations.FS)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if err := migrate.Up(ctx, owner, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	e := env{owner: owner, tenantA: newID(t), tenantB: newID(t), admin: newID(t), adminB: newID(t)}
	for _, id := range []string{e.tenantA, e.tenantB} {
		if _, err := owner.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1::uuid, 'SYNTH-documents', '{}'::jsonb, true)`, id); err != nil {
			t.Fatalf("insert synthetic tenant: %v", err)
		}
	}
	addUser(ctx, t, owner, e.tenantA, e.admin, "admin")
	addUser(ctx, t, owner, e.tenantB, e.adminB, "admin")
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("NEWMILL_TEST_DB_DSN could not be parsed as a connection string")
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, `SET ROLE newmill_app`)
		return err
	}
	app, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	t.Cleanup(app.Close)
	e.store, err = New(app)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func doc(t *testing.T, e env, ownerID string, at time.Time) documents.Document {
	return documents.Document{ID: newID(t), TenantID: e.tenantA, OwnerType: "tasks.item", OwnerID: ownerID, Title: "SYNTH scan",
		ContentType: "application/pdf", Size: 10, SHA256: synthSHA, CreatedBy: e.admin, CreatedAt: at, Synthetic: true}
}

func TestStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	older, newer := doc(t, e, "item-1", synthNow), doc(t, e, "item-1", synthNow.Add(time.Minute))
	for _, d := range []documents.Document{older, newer} {
		if err := e.store.Insert(ctx, d); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}
	if err := e.store.Insert(ctx, older); !errors.Is(err, documents.ErrDuplicate) {
		t.Errorf("duplicate insert: %v", err)
	}
	got, err := e.store.Get(ctx, e.tenantA, older.ID)
	if err != nil || got.Title != older.Title || !got.CreatedAt.Equal(older.CreatedAt) || got.Status() != documents.Pending {
		t.Fatalf("get: %+v %v", got, err)
	}
	if _, err := e.store.Get(ctx, e.tenantB, older.ID); !errors.Is(err, documents.ErrNotFound) {
		t.Errorf("other tenant reads the row: %v", err)
	}
	list, err := e.store.List(ctx, e.tenantA, "tasks.item", "item-1")
	if err != nil || len(list) != 2 || list[0].ID != newer.ID {
		t.Fatalf("list: %d %v", len(list), err)
	}
	up := newID(t)
	if err := e.store.Attach(ctx, e.tenantA, older.ID, up); err != nil {
		t.Fatalf("attach: %v", err)
	}
	if err := e.store.Attach(ctx, e.tenantA, older.ID, newID(t)); !errors.Is(err, documents.ErrConflict) {
		t.Errorf("second attach: %v", err)
	}
	if err := e.store.Attach(ctx, e.tenantA, newID(t), up); !errors.Is(err, documents.ErrNotFound) {
		t.Errorf("attach missing: %v", err)
	}
	if err := e.store.Erase(ctx, e.tenantA, older.ID, e.admin, synthNow.Add(time.Hour)); err != nil {
		t.Fatalf("erase: %v", err)
	}
	got, _ = e.store.Get(ctx, e.tenantA, older.ID)
	if got.Status() != documents.Erased || got.Title != documents.ErasedTitle || got.ErasedBy != e.admin || got.UploadID != up {
		t.Errorf("erased row: %+v", got)
	}
	if err := e.store.Erase(ctx, e.tenantA, older.ID, e.admin, synthNow); err != nil {
		t.Errorf("erase again: %v", err)
	}
	if err := e.store.Attach(ctx, e.tenantA, newer.ID, up); err != nil {
		t.Fatalf("attach newer: %v", err)
	}
	if err := e.store.Erase(ctx, e.tenantA, newID(t), e.admin, synthNow); !errors.Is(err, documents.ErrNotFound) {
		t.Errorf("erase missing: %v", err)
	}
}

// The app role cannot delete a row, nor change a column outside the grant,
// and the table refuses an erased row with its title kept.
func TestTableRules(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	d := doc(t, e, "item-2", synthNow)
	if err := e.store.Insert(ctx, d); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`DELETE FROM documents WHERE id = $1::uuid`,
		`UPDATE documents SET owner_id = 'item-3' WHERE id = $1::uuid`,
		`UPDATE documents SET erased_at = now(), erased_by = created_by WHERE id = $1::uuid`,
	} {
		err := tenancy.WithTenant(ctx, e.store.pool, e.tenantA, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, q, d.ID)
			return err
		})
		if err == nil {
			t.Errorf("allowed: %s", strings.Fields(q)[0]+" "+strings.Fields(q)[3])
		}
	}
}

func TestEraseByJobAndFileMark(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	withFile, bare := doc(t, e, "item-4", synthNow), doc(t, e, "item-4", synthNow)
	for _, d := range []documents.Document{withFile, bare} {
		if err := e.store.Insert(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	up := newID(t)
	if err := e.store.Attach(ctx, e.tenantA, withFile.ID, up); err != nil {
		t.Fatal(err)
	}
	if err := e.store.MarkFileErased(ctx, e.tenantA, withFile.ID, synthNow); !errors.Is(err, documents.ErrConflict) {
		t.Errorf("mark before erase: %v", err)
	}
	for _, d := range []documents.Document{withFile, bare} {
		ok, err := e.store.EraseByJob(ctx, e.tenantA, d.ID, "customers", synthNow.Add(time.Hour))
		if !ok || err != nil {
			t.Fatalf("erase by job: %v %v", ok, err)
		}
	}
	if ok, err := e.store.EraseByJob(ctx, e.tenantA, bare.ID, "customers", synthNow); ok || err != nil {
		t.Errorf("erase by job again: %v %v", ok, err)
	}
	if _, err := e.store.EraseByJob(ctx, e.tenantA, newID(t), "customers", synthNow); !errors.Is(err, documents.ErrNotFound) {
		t.Errorf("erase missing: %v", err)
	}
	if _, err := e.store.EraseByJob(ctx, e.tenantB, bare.ID, "customers", synthNow); !errors.Is(err, documents.ErrNotFound) {
		t.Errorf("other tenant erased: %v", err)
	}
	got, _ := e.store.Get(ctx, e.tenantA, withFile.ID)
	if got.ErasedByJob != "customers" || got.ErasedBy != "" || got.Title != documents.ErasedTitle || got.FileErasedAt != nil || got.Validate() != nil {
		t.Errorf("erased by job: %+v", got)
	}
	// Since 11003 a document with no upload is marked too: its in-flight
	// uploads were erased by ref.
	if err := e.store.MarkFileErased(ctx, e.tenantA, bare.ID, synthNow); err != nil {
		t.Errorf("mark without upload: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := e.store.MarkFileErased(ctx, e.tenantA, withFile.ID, synthNow.Add(2*time.Hour)); err != nil {
			t.Fatalf("mark %d: %v", i, err)
		}
	}
	got, _ = e.store.Get(ctx, e.tenantA, withFile.ID)
	if got.FileErasedAt == nil || !got.FileErasedAt.Equal(synthNow.Add(2*time.Hour)) {
		t.Errorf("file mark: %+v", got.FileErasedAt)
	}
	// The table keeps one of erased_by and erased_by_job.
	err := tenancy.WithTenant(ctx, e.store.pool, e.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE documents SET erased_by = created_by WHERE id = $1::uuid`, bare.ID)
		return err
	})
	if err == nil {
		t.Error("a row with both erased_by and erased_by_job was kept")
	}
}
