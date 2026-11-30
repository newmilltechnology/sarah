package portalpg

import (
	"bytes"
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/portal"
	portalmigrations "newmill-platform/internal/modules/portal/migrations"
	"newmill-platform/internal/modules/portal/portalfixtures"
	"newmill-platform/internal/tenancy"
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

type seeded struct {
	pool             *pgxpool.Pool
	store            *Store
	tenantA, tenantB string
	staffA, staffB   string
}

func insertTenant(ctx context.Context, t *testing.T, pool *pgxpool.Pool, name string) string {
	t.Helper()
	id := portalfixtures.NewID()
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`, id, name); err != nil {
		t.Fatalf("insert synthetic tenant: %v", err)
	}
	return id
}

func insertStaff(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantID, name string) string {
	t.Helper()
	id := portalfixtures.NewID()
	err := tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, synthetic)
			 VALUES ($1, $2, $3, $4, 'clinician', $5, true)`,
			id, tenantID, name+"@example.invalid", name, "SYNTH-unusable-hash")
		return err
	})
	if err != nil {
		t.Fatalf("insert synthetic staff: %v", err)
	}
	return id
}

func setup(ctx context.Context, t *testing.T) seeded {
	t.Helper()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset test database: %v", err)
	}
	t.Cleanup(func() { _ = testdb.Reset(context.WithoutCancel(ctx), pool) })
	merged, err := migrate.Merge(coremigrations.FS, portalmigrations.FS)
	if err != nil {
		t.Fatalf("merge migrations: %v", err)
	}
	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	s := seeded{pool: pool}
	s.tenantA = insertTenant(ctx, t, pool, "SYNTH-portalpg-tenant-a")
	s.tenantB = insertTenant(ctx, t, pool, "SYNTH-portalpg-tenant-b")
	s.staffA = insertStaff(ctx, t, pool, s.tenantA, "SYNTH-portalpg-staff-a")
	s.staffB = insertStaff(ctx, t, pool, s.tenantB, "SYNTH-portalpg-staff-b")
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	s.store, err = New(pool, key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLinksOverPostgres(t *testing.T) {
	ctx := context.Background()
	s := setup(ctx, t)
	now := time.Now()
	ref := portalfixtures.NewID()
	l, tok := portalfixtures.Link(s.tenantA, portalfixtures.NewID(), ref, s.staffA, now, time.Hour)
	if err := s.store.InsertLink(ctx, l); err != nil {
		t.Fatalf("InsertLink: %v", err)
	}
	if err := s.store.InsertLink(ctx, l); !errors.Is(err, portal.ErrDuplicate) {
		t.Fatalf("duplicate: %v", err)
	}
	hash, _ := portal.HashToken(tok)
	got, err := s.store.LinkByTokenHash(ctx, s.tenantA, hash)
	if err != nil || got.ID != l.ID || !bytes.Equal(got.TokenHash, hash) || !got.Synthetic {
		t.Fatalf("by hash: %v", err)
	}
	if _, err := s.store.LinkByTokenHash(ctx, s.tenantB, hash); !errors.Is(err, portal.ErrNotFound) {
		t.Fatalf("clinic B sees a link of clinic A: %v", err)
	}
	if err := s.store.UseLink(ctx, s.tenantB, l.ID, now); !errors.Is(err, portal.ErrNotFound) {
		t.Fatalf("clinic B uses a link of clinic A: %v", err)
	}

	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.store.UseLink(ctx, s.tenantA, l.ID, now) == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d concurrent uses won", wins.Load())
	}

	l2, _ := portalfixtures.Link(s.tenantA, portalfixtures.NewID(), ref, s.staffA, now, time.Hour)
	if err := s.store.InsertLink(ctx, l2); err != nil {
		t.Fatal(err)
	}
	var lockedBy atomic.Int32
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, locked, err := s.store.RecordFailedCheck(ctx, s.tenantA, l2.ID, now, 5); err == nil && locked {
				lockedBy.Add(1)
			}
		}()
	}
	wg.Wait()
	got, _ = s.store.LinkByID(ctx, s.tenantA, l2.ID)
	if lockedBy.Load() != 1 || got.FailedChecks != 5 || got.LockedAt == nil {
		t.Fatalf("lock: by %d, failed %d", lockedBy.Load(), got.FailedChecks)
	}
	if err := s.store.RevokeLink(ctx, s.tenantA, l2.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := s.store.RevokeLink(ctx, s.tenantB, l2.ID, now); !errors.Is(err, portal.ErrNotFound) {
		t.Fatalf("clinic B revokes: %v", err)
	}

	// Row level security alone hides clinic A's rows from clinic B.
	err = tenancy.WithTenant(ctx, s.pool, s.tenantB, func(ctx context.Context, tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM portal_links`).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Errorf("clinic B sees %d links without a filter", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestBookingRequestsOverPostgres(t *testing.T) {
	ctx := context.Background()
	s := setup(ctx, t)
	now := time.Now()
	b := portalfixtures.BookingRequest(s.tenantA, s.staffA, portalfixtures.NewID(), now.Add(24*time.Hour), now)
	if err := s.store.InsertBookingRequest(ctx, b); err != nil {
		t.Fatalf("InsertBookingRequest: %v", err)
	}
	foreign := portalfixtures.BookingRequest(s.tenantA, s.staffB, portalfixtures.NewID(), now.Add(24*time.Hour), now)
	if err := s.store.InsertBookingRequest(ctx, foreign); !errors.Is(err, portal.ErrNotFound) {
		t.Fatalf("staff member of tenant B accepted: %v", err)
	}
	got, err := s.store.BookingRequestByID(ctx, s.tenantA, b.ID)
	if err != nil || got.RequesterName != b.RequesterName || got.Status != portal.StatusPending {
		t.Fatalf("round trip: %v", err)
	}
	if _, err := s.store.BookingRequestByID(ctx, s.tenantB, b.ID); !errors.Is(err, portal.ErrNotFound) {
		t.Fatalf("clinic B reads request: %v", err)
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		st := portal.StatusConfirmed
		if i%2 == 1 {
			st = portal.StatusDeclined
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.store.DecideBookingRequest(ctx, s.tenantA, b.ID, st, s.staffA, apptFor(st), now) == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d decisions won", wins.Load())
	}
	decided, err := s.store.BookingRequestByID(ctx, s.tenantA, b.ID)
	if err != nil || (decided.Status == portal.StatusConfirmed) != (decided.AppointmentID != "") || decided.DecidedBy != s.staffA {
		t.Fatalf("decision fields: %v", err)
	}
	if err := s.store.DecideBookingRequest(ctx, s.tenantA, b.ID, portal.StatusDeclined, s.staffA, "", now); !errors.Is(err, portal.ErrBadTransition) {
		t.Fatalf("second decision: %v", err)
	}
	pending, err := s.store.BookingRequests(ctx, s.tenantA, portal.StatusPending)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending after decide: %v %d", err, len(pending))
	}
}

// apptFor is the appointment id a decision to status carries.
func apptFor(status string) string {
	if status == portal.StatusConfirmed {
		return portalfixtures.NewID()
	}
	return ""
}

// TestCompleteLinkOverPostgres: CompleteLink is all or nothing (a failing
// write leaves the link open and its rows unwritten), a completed link
// does not complete again, and of concurrent calls exactly one wins. It
// also stores a link of another purpose, with no ref and no verifier, as
// 8006 allows.
func TestCompleteLinkOverPostgres(t *testing.T) {
	ctx := context.Background()
	s := setup(ctx, t)
	now := time.Now()
	client := portalfixtures.NewID()
	ref := portalfixtures.NewID()
	l, _ := portalfixtures.Link(s.tenantA, client, ref, s.staffA, now, time.Hour)
	if err := s.store.InsertLink(ctx, l); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("SYNTH write failed")
	err := s.store.CompleteLink(ctx, s.tenantA, l.ID, now, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1`); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("failing write: %v", err)
	}
	if got, _ := s.store.LinkByID(ctx, s.tenantA, l.ID); got.UsedAt != nil {
		t.Fatal("a failing write used the link")
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.store.CompleteLink(ctx, s.tenantA, l.ID, now, func(ctx context.Context, tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `SELECT 1`)
				return err
			}) == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d concurrent completes won", wins.Load())
	}
	ran := false
	err = s.store.CompleteLink(ctx, s.tenantA, l.ID, now, func(context.Context, pgx.Tx) error { ran = true; return nil })
	if !errors.Is(err, portal.ErrLinkUnusable) || ran {
		t.Fatalf("second complete: %v (write ran %v)", err, ran)
	}
	if err := s.store.CompleteLink(ctx, s.tenantB, l.ID, now, func(context.Context, pgx.Tx) error { return nil }); !errors.Is(err, portal.ErrNotFound) {
		t.Fatalf("clinic B completes clinic A's link: %v", err)
	}

	other, _ := portalfixtures.Link(s.tenantA, client, "", s.staffA, now, time.Hour)
	other.Purpose, other.Verify = "synth.notice", portal.VerifyNone
	if err := s.store.InsertLink(ctx, other); err != nil {
		t.Fatalf("link of another purpose: %v", err)
	}
	got, err := s.store.LinkByID(ctx, s.tenantA, other.ID)
	if err != nil || got.RefID != "" || got.Purpose != "synth.notice" || got.Verify != portal.VerifyNone {
		t.Fatalf("read back: %v", err)
	}
	if links, err := s.store.LinksForSubject(ctx, s.tenantA, client); err != nil || len(links) != 2 {
		t.Fatalf("LinksForSubject: %v", err)
	}
}

// TestMigration8007OverPostgres: 8007 drops the portal's intake tables;
// its down file brings them back empty, and up drops them again.
func TestMigration8007OverPostgres(t *testing.T) {
	ctx := context.Background()
	s := setup(ctx, t)
	tables := func() int {
		var n int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public'
			AND tablename IN ('portal_forms', 'portal_submissions')`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := tables(); n != 0 {
		t.Fatalf("%d intake tables after 8007", n)
	}
	merged, err := migrate.Merge(coremigrations.FS, portalmigrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if done, err := migrate.Down(ctx, s.pool, merged); err != nil || !done {
		t.Fatalf("down 8007: %v", err)
	}
	if n := tables(); n != 2 {
		t.Fatalf("%d intake tables after 8007 down", n)
	}
	if err := migrate.Up(ctx, s.pool, merged); err != nil {
		t.Fatalf("up 8007: %v", err)
	}
	if n := tables(); n != 0 {
		t.Fatalf("%d intake tables after 8007 up again", n)
	}
}
