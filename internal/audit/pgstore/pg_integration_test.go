package pgstore

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	"newmill-platform/server/migrations"
)

var (
	_ tenancy.Pool = (*pgxpool.Pool)(nil)
	_ migrate.Pool = (*pgxpool.Pool)(nil)
)

// advisoryLockKey is the same key internal/migrate's and internal/tenancy's
// integration tests take, so the packages do not reset the test schema
// under each other.
const advisoryLockKey = "newmill-platform integration tests"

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
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, advisoryLockKey); err != nil {
		conn.Release()
		t.Fatalf("acquire test lock: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, advisoryLockKey)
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

func insertTenant(ctx context.Context, t *testing.T, pool *pgxpool.Pool, name string) string {
	t.Helper()
	id := newTestUUID(t)
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
		id, name); err != nil {
		t.Fatalf("insert synthetic tenant: %v", err)
	}
	return id
}

// setupAuditDB resets the core schema, applies the migrations to it and
// inserts one synthetic tenant.
func setupAuditDB(ctx context.Context, t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	dropAll(ctx, t, pool)
	t.Cleanup(func() { dropAll(ctx, t, pool) })

	if err := migrate.Up(ctx, pool, migrations.FS); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	return pool, insertTenant(ctx, t, pool, "SYNTH-tenant-audit-a")
}

// synthAuditEvent returns a synthetic event for tenantID numbered i, stamped
// at a whole-microsecond UTC time. The fifth event leaves ActorUserID,
// ObjectID and Source empty so the NULL round trip is covered too.
func synthAuditEvent(tenantID, actorUserID string, i int) audit.Event {
	e := audit.Event{
		TenantID:    tenantID,
		ActorUserID: actorUserID,
		Action:      "SYNTH-action.view",
		ObjectType:  "SYNTH-record",
		ObjectID:    fmt.Sprintf("SYNTH-object-%02d", i),
		Outcome:     "SYNTH-allow",
		Source:      "SYNTH-desktop",
		At:          time.Date(2026, 11, 2, 8, 0, 0, i*1000, time.UTC),
	}
	if i == 5 {
		e.ActorUserID, e.ObjectID, e.Source = "", "", ""
	}
	return e
}

func TestWriterChainOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenant := setupAuditDB(ctx, t)
	user := newTestUUID(t)

	writer := audit.NewWriter(New(pool))
	for i := 0; i < 20; i++ {
		if err := writer.Record(ctx, synthAuditEvent(tenant, user, i)); err != nil {
			t.Fatalf("Record %d: %v", i, err)
		}
	}

	events, err := New(pool).All(ctx, tenant)
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	if len(events) != 20 {
		t.Fatalf("All returned %d events; want 20", len(events))
	}
	if ok, firstBad := audit.Verify(events); !ok {
		t.Errorf("chain read back from PostgreSQL does not verify, first bad event %d", firstBad)
	}
	if events[0].PrevHash != audit.GenesisPrevHash {
		t.Errorf("first PrevHash = %q; want the 64 zeros", events[0].PrevHash)
	}
	for i, e := range events {
		want := synthAuditEvent(tenant, user, i)
		if !e.At.Equal(want.At) {
			t.Errorf("event %d At = %v; want %v", i, e.At, want.At)
		}
		if e.At.Location() != time.UTC {
			t.Errorf("event %d At is in zone %q; want UTC", i, e.At.Location())
		}
		if e.Hash != audit.ComputeHash(e) || len(e.Hash) != 64 {
			t.Errorf("event %d hash does not look like a round-tripped 32-byte digest", i)
		}
	}
	if events[4].ActorUserID != user {
		t.Errorf("ActorUserID round trip = %q; want %q", events[4].ActorUserID, user)
	}
	if events[5].ActorUserID != "" || events[5].ObjectID != "" || events[5].Source != "" {
		t.Errorf("NULL actor, object and source read back as %q, %q and %q; want empty strings",
			events[5].ActorUserID, events[5].ObjectID, events[5].Source)
	}
	if events[19].ObjectID != "SYNTH-object-19" {
		t.Errorf("ObjectID round trip = %q; want SYNTH-object-19", events[19].ObjectID)
	}
}

func TestTenantChainsAreIndependentOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenantA := setupAuditDB(ctx, t)
	tenantB := insertTenant(ctx, t, pool, "SYNTH-tenant-audit-b")

	writer := audit.NewWriter(New(pool))
	for i := 0; i < 5; i++ {
		if err := writer.Record(ctx, synthAuditEvent(tenantA, newTestUUID(t), i)); err != nil {
			t.Fatalf("Record a %d: %v", i, err)
		}
		if err := writer.Record(ctx, synthAuditEvent(tenantB, newTestUUID(t), i)); err != nil {
			t.Fatalf("Record b %d: %v", i, err)
		}
	}

	store := New(pool)
	chainA, err := store.All(ctx, tenantA)
	if err != nil {
		t.Fatalf("All a: %v", err)
	}
	chainB, err := store.All(ctx, tenantB)
	if err != nil {
		t.Fatalf("All b: %v", err)
	}
	if len(chainA) != 5 || len(chainB) != 5 {
		t.Fatalf("chains hold %d and %d events; want 5 and 5", len(chainA), len(chainB))
	}
	for i := range chainA {
		if chainA[i].TenantID != tenantA {
			t.Errorf("chain a event %d has TenantID %q", i, chainA[i].TenantID)
		}
		if chainB[i].TenantID != tenantB {
			t.Errorf("chain b event %d has TenantID %q", i, chainB[i].TenantID)
		}
	}
	if ok, firstBad := audit.Verify(chainA); !ok {
		t.Errorf("chain a does not verify, first bad event %d", firstBad)
	}
	if ok, firstBad := audit.Verify(chainB); !ok {
		t.Errorf("chain b does not verify, first bad event %d", firstBad)
	}
	if chainB[0].PrevHash != audit.GenesisPrevHash {
		t.Error("chain b does not start at genesis; it is not independent of chain a")
	}
	if chainA[len(chainA)-1].Hash == chainB[len(chainB)-1].Hash {
		t.Error("the two chains end at the same hash; they are not independent")
	}
}

func TestStalePrevHashIsRefusedOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenant := setupAuditDB(ctx, t)
	user := newTestUUID(t)

	writer := audit.NewWriter(New(pool))
	if err := writer.Record(ctx, synthAuditEvent(tenant, user, 0)); err != nil {
		t.Fatalf("Record: %v", err)
	}

	// One row exists, so the genesis hash is stale for the next event.
	stale := synthAuditEvent(tenant, user, 99)
	stale.PrevHash = audit.GenesisPrevHash
	stale.Hash = audit.ComputeHash(stale)
	if err := New(pool).Append(ctx, stale); !errors.Is(err, ErrChainConflict) {
		t.Fatalf("Append with a stale PrevHash = %v; want ErrChainConflict", err)
	}

	events, err := New(pool).All(ctx, tenant)
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("the refused Append left %d rows; want the conflict to write nothing", len(events))
	}

	// The chain is intact: the writer keeps appending after the conflict.
	for i := 1; i < 3; i++ {
		if err := writer.Record(ctx, synthAuditEvent(tenant, user, i)); err != nil {
			t.Fatalf("Record %d: %v", i, err)
		}
	}
	events, err = New(pool).All(ctx, tenant)
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("All returned %d events; want 3", len(events))
	}
	if ok, firstBad := audit.Verify(events); !ok {
		t.Errorf("chain does not verify after the refused Append, first bad event %d", firstBad)
	}
}

func TestClockStampedChainVerifiesOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenant := setupAuditDB(ctx, t)
	user := newTestUUID(t)

	// A zero At makes audit.Writer take the clock, which ticks in
	// nanoseconds. The chain only verifies after a round trip through
	// timestamptz because the Writer stamps At at whole microseconds.
	writer := audit.NewWriter(New(pool))
	for i := 0; i < 10; i++ {
		e := synthAuditEvent(tenant, user, i)
		e.At = time.Time{}
		if err := writer.Record(ctx, e); err != nil {
			t.Fatalf("Record %d: %v", i, err)
		}
	}

	events, err := New(pool).All(ctx, tenant)
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	if len(events) != 10 {
		t.Fatalf("All returned %d events; want 10", len(events))
	}
	for i, e := range events {
		if e.At.IsZero() {
			t.Errorf("event %d kept a zero At", i)
		}
		if e.At.Nanosecond()%1000 != 0 {
			t.Errorf("event %d At has sub-microsecond digits after the round trip", i)
		}
	}
	if ok, firstBad := audit.Verify(events); !ok {
		t.Errorf("clock-stamped chain read back from PostgreSQL does not verify, first bad event %d", firstBad)
	}
}

func TestTamperedActionIsDetectedOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenant := setupAuditDB(ctx, t)
	user := newTestUUID(t)
	const tamperedIndex = 3

	writer := audit.NewWriter(New(pool))
	for i := 0; i < 6; i++ {
		if err := writer.Record(ctx, synthAuditEvent(tenant, user, i)); err != nil {
			t.Fatalf("Record %d: %v", i, err)
		}
	}

	// Tamper by hand as the DSN's login, which owns the tables, inside
	// tenancy.WithTenant: row level security is forced even for the owner.
	err := tenancy.WithTenant(ctx, pool, tenant, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE audit_log SET action = 'SYNTH-tampered' WHERE id = (SELECT id FROM audit_log ORDER BY id LIMIT 1 OFFSET $1)`,
			tamperedIndex)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("tamper touched %d rows; want 1", tag.RowsAffected())
		}
		return nil
	})
	if err != nil {
		t.Fatalf("tamper with one action: %v", err)
	}

	events, err := New(pool).All(ctx, tenant)
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	if len(events) != 6 {
		t.Fatalf("All returned %d events; want 6", len(events))
	}
	ok, firstBad := audit.Verify(events)
	if ok {
		t.Fatal("a chain with a hand-edited action verifies; Verify must report the row")
	}
	if firstBad != tamperedIndex {
		t.Errorf("firstBad = %d; want %d", firstBad, tamperedIndex)
	}
}

func TestAppendChainedOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenant := setupAuditDB(ctx, t)
	user := newTestUUID(t)
	store := New(pool)

	if err := audit.NewWriter(store).Record(ctx, synthAuditEvent(tenant, user, 0)); err != nil {
		t.Fatalf("Record: %v", err)
	}
	batch := []audit.Event{synthAuditEvent(tenant, user, 1), synthAuditEvent(tenant, user, 2), synthAuditEvent(tenant, user, 3)}
	batch[0].PrevHash, batch[0].Hash = "SYNTH-junk", "SYNTH-junk"
	if err := store.AppendChained(ctx, batch); err != nil {
		t.Fatalf("AppendChained: %v", err)
	}
	events, err := store.All(ctx, tenant)
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	if len(events) != 4 {
		t.Fatalf("All returned %d events; want 4", len(events))
	}
	if ok, firstBad := audit.Verify(events); !ok {
		t.Errorf("chain does not verify after AppendChained, first bad event %d", firstBad)
	}
}

func TestTwoWritersOnTwoPoolsOverPostgres(t *testing.T) {
	ctx := context.Background()
	poolA, tenant := setupAuditDB(ctx, t)
	poolB := testPool(ctx, t)
	user := newTestUUID(t)

	writers := []*audit.Writer{audit.NewWriter(New(poolA)), audit.NewWriter(New(poolB))}
	errs := make(chan error, 40)
	var wg sync.WaitGroup
	for w, writer := range writers {
		wg.Add(1)
		go func(w int, writer *audit.Writer) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				e := synthAuditEvent(tenant, user, w*100+i)
				e.At = time.Time{}
				errs <- writer.Record(ctx, e)
			}
		}(w, writer)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("Record from one of two writers: %v", err)
		}
	}
	events, err := New(poolA).All(ctx, tenant)
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	if len(events) != 40 {
		t.Fatalf("All returned %d events; want 40", len(events))
	}
	if ok, firstBad := audit.Verify(events); !ok {
		t.Errorf("chain written by two writers does not verify, first bad event %d", firstBad)
	}
}
