package pgcareteam

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/careteam"
	"newmill-platform/internal/migrate"
	"newmill-platform/server/migrations"
)

// Live tests for task 673, the care-team audit outbox (migration 0012). They
// skip without NEWMILL_TEST_DB_DSN, as every live test here does.

func tableExists(ctx context.Context, t *testing.T, pool *pgxpool.Pool, table string) bool {
	t.Helper()
	var ok bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&ok); err != nil {
		t.Fatalf("look up %s: %v", table, err)
	}
	return ok
}

func columnExists(ctx context.Context, t *testing.T, pool *pgxpool.Pool, table, column string) bool {
	t.Helper()
	var ok bool
	err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = $1 AND column_name = $2)`,
		table, column).Scan(&ok)
	if err != nil {
		t.Fatalf("look up %s.%s: %v", table, column, err)
	}
	return ok
}

func TestMigration0012UpAndDownOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setup(ctx, t)
	if !tableExists(ctx, t, fx.pool, "audit_outbox") || !columnExists(ctx, t, fx.pool, "care_team", "activated_at") {
		t.Fatal("after 0012 up, audit_outbox or care_team.activated_at is missing")
	}
	downThrough(ctx, t, fx.pool, 12)
	if tableExists(ctx, t, fx.pool, "audit_outbox") || columnExists(ctx, t, fx.pool, "care_team", "activated_at") {
		t.Fatal("after 0012 down, audit_outbox or care_team.activated_at is still there")
	}
	if err := migrate.Up(ctx, fx.pool, migrations.FS); err != nil {
		t.Fatalf("migrate.Up again: %v", err)
	}
}

func liveEvent(tenantID, action, memberID string, at time.Time) audit.Event {
	e := synthEvent(tenantID, action, at)
	e.ObjectID = memberID
	return e
}

func verifyChain(ctx context.Context, t *testing.T, chain *pgstore.Store, tenantID string, want int) {
	t.Helper()
	all, err := chain.All(ctx, tenantID)
	if err != nil {
		t.Fatalf("read chain: %v", err)
	}
	if ok, bad := audit.Verify(all); !ok {
		t.Fatalf("chain does not verify at %d", bad)
	}
	if len(all) != want {
		t.Fatalf("chain holds %d events; want %d", len(all), want)
	}
}

func onTeam(ctx context.Context, t *testing.T, fx fixture, clinicianID, clientRef string) (both bool, either bool) {
	t.Helper()
	src := pgpolicy.New(fx.pool)
	all, err := src.Policy(ctx, fx.tenantA)
	if err != nil {
		t.Fatalf("Policy: %v", err)
	}
	one, err := src.PolicyFor(ctx, fx.tenantA, clinicianID)
	if err != nil {
		t.Fatalf("PolicyFor: %v", err)
	}
	a := all.CareTeam != nil && all.CareTeam.OnCareTeam(fx.tenantA, clinicianID, clientRef)
	b := one.CareTeam != nil && one.CareTeam.OnCareTeam(fx.tenantA, clinicianID, clientRef)
	return a && b, a || b
}

func TestAddGrantsOnlyAfterRelayOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setup(ctx, t)
	s, chain := New(fx.pool), pgstore.New(fx.pool)
	at := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	id := newMemberID(t)
	m, err := s.Add(ctx, id, fx.tenantA, fx.clinicianA, fx.client, at, liveEvent(fx.tenantA, careteam.AuditAdd, id, at))
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if _, either := onTeam(ctx, t, fx, fx.clinicianA, fx.client); either {
		t.Fatal("a pending membership granted access before the relay ran")
	}
	pending, err := s.PendingForTenant(ctx, fx.tenantA)
	if err != nil || len(pending) != 1 || pending[0].ID != m.ID || !pending[0].Pending() {
		t.Fatalf("PendingForTenant = %+v, %v; want the pending membership", pending, err)
	}
	if list, _ := s.ListActiveForClient(ctx, fx.tenantA, fx.client); len(list) != 1 || list[0].ActivatedAt != nil {
		t.Fatalf("ListActiveForClient = %+v; want the membership, pending", list)
	}
	n, err := audit.NewRelay(chain).Run(ctx, fx.tenantA)
	if err != nil || n != 1 {
		t.Fatalf("relay Run = %d, %v; want 1", n, err)
	}
	if both, _ := onTeam(ctx, t, fx, fx.clinicianA, fx.client); !both {
		t.Fatal("after the relay, Policy and PolicyFor do not both grant the membership")
	}
	verifyChain(ctx, t, chain, fx.tenantA, 1)
	if pending, _ := s.PendingForTenant(ctx, fx.tenantA); len(pending) != 0 {
		t.Fatalf("PendingForTenant after relay = %+v; want none", pending)
	}
	if n, err := audit.NewRelay(chain).Run(ctx, fx.tenantA); err != nil || n != 0 {
		t.Fatalf("second relay Run = %d, %v; want 0", n, err)
	}
	// Deliver for another clinic finds nothing of this one's.
	if n, err := chain.Deliver(ctx, fx.tenantB, []int64{1, 2, 3}); err != nil || n != 0 {
		t.Fatalf("Deliver for another clinic = %d, %v; want 0", n, err)
	}
}

func TestEndDeniesBeforeRelayOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setup(ctx, t)
	s, chain := New(fx.pool), pgstore.New(fx.pool)
	at := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	id := newMemberID(t)
	if _, err := s.Add(ctx, id, fx.tenantA, fx.clinicianA, fx.client, at, liveEvent(fx.tenantA, careteam.AuditAdd, id, at)); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if _, err := audit.NewRelay(chain).Run(ctx, fx.tenantA); err != nil {
		t.Fatalf("relay the add: %v", err)
	}
	end := at.Add(time.Hour)
	if err := s.End(ctx, fx.tenantA, id, end, liveEvent(fx.tenantA, careteam.AuditEnd, id, end)); err != nil {
		t.Fatalf("End: %v", err)
	}
	if _, either := onTeam(ctx, t, fx, fx.clinicianA, fx.client); either {
		t.Fatal("an ended membership still granted access before its record landed")
	}
	pending, _ := s.PendingForTenant(ctx, fx.tenantA)
	if len(pending) != 1 || pending[0].ID != id || pending[0].EndedAt == nil {
		t.Fatalf("PendingForTenant = %+v; want the ended membership", pending)
	}
	// A refused end saves no outbox row.
	if err := s.End(ctx, fx.tenantA, id, end, liveEvent(fx.tenantA, careteam.AuditEnd, id, end)); !errors.Is(err, careteam.ErrAlreadyEnded) {
		t.Fatalf("End twice = %v; want ErrAlreadyEnded", err)
	}
	if p, _ := chain.Pending(ctx, fx.tenantA, 100); len(p) != 1 {
		t.Fatalf("pending outbox rows = %d; want only the one end", len(p))
	}
	if n, err := audit.NewRelay(chain).Run(ctx, fx.tenantA); err != nil || n != 1 {
		t.Fatalf("relay the end = %d, %v; want 1", n, err)
	}
	verifyChain(ctx, t, chain, fx.tenantA, 2)
	if pending, _ := s.PendingForTenant(ctx, fx.tenantA); len(pending) != 0 {
		t.Fatalf("PendingForTenant after relay = %+v; want none", pending)
	}
}

func TestTwoRelaysDeliverEachEventOnceOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setup(ctx, t)
	second, err := pgxpool.New(ctx, os.Getenv("NEWMILL_TEST_DB_DSN"))
	if err != nil {
		t.Fatal("NEWMILL_TEST_DB_DSN could not be parsed as a connection string")
	}
	t.Cleanup(second.Close)
	s := New(fx.pool)
	at := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	const adds = 30
	for i := 0; i < adds; i++ {
		id := newMemberID(t)
		when := at.Add(time.Duration(i) * time.Minute)
		if _, err := s.Add(ctx, id, fx.tenantA, fx.clinicianA, newID(t), when, liveEvent(fx.tenantA, careteam.AuditAdd, id, when)); err != nil {
			t.Fatalf("Add %d: %v", i, err)
		}
	}
	relays := []*audit.Relay{audit.NewRelay(pgstore.New(fx.pool)), audit.NewRelay(pgstore.New(second))}
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		total int
		errs  []error
	)
	for _, r := range relays {
		wg.Add(1)
		go func(r *audit.Relay) {
			defer wg.Done()
			n, err := r.Run(ctx, fx.tenantA)
			mu.Lock()
			defer mu.Unlock()
			total += n
			if err != nil {
				errs = append(errs, err)
			}
		}(r)
	}
	wg.Wait()
	if len(errs) != 0 {
		t.Fatalf("relay errors: %v", errs)
	}
	if total != adds {
		t.Fatalf("two relays delivered %d events; want each of %d exactly once", total, adds)
	}
	verifyChain(ctx, t, pgstore.New(fx.pool), fx.tenantA, adds)
}

func TestAppRoleMayInsertAndUpdateOutboxButNotDeleteOverPostgres(t *testing.T) {
	ctx := context.Background()
	fx := setup(ctx, t)
	conn, err := fx.pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SET ROLE newmill_app`); err != nil {
		t.Skipf("cannot assume role newmill_app: %v", err)
	}
	defer func() { _, _ = conn.Exec(context.WithoutCancel(ctx), `RESET ROLE`) }()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, fx.tenantA); err != nil {
		t.Fatalf("set app.tenant_id: %v", err)
	}
	at := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	if err := pgstore.EnqueueTx(ctx, tx, liveEvent(fx.tenantA, careteam.AuditAdd, "SYNTH-member", at), ""); err != nil {
		t.Fatalf("insert into audit_outbox as newmill_app: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE audit_outbox SET delivered_at = now() WHERE tenant_id = $1`, fx.tenantA); err != nil {
		t.Fatalf("update audit_outbox as newmill_app: %v", err)
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		t.Fatalf("savepoint: %v", err)
	}
	_, err = sp.Exec(ctx, `DELETE FROM audit_outbox`)
	var pgErr *pgconn.PgError
	if err == nil || !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("DELETE from audit_outbox as newmill_app = %v; want SQLSTATE 42501", err)
	}
	_ = sp.Rollback(ctx)
}

// downThrough rolls the core migrations back one at a time until version
// and every later one are undone, so a test of one migration's down step
// does not break when a later migration is added.
func downThrough(ctx context.Context, t *testing.T, pool *pgxpool.Pool, version int64) {
	t.Helper()
	all, err := migrate.FromFS(migrations.FS)
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}
	for _, m := range all {
		if m.Version < version {
			continue
		}
		if rolled, err := migrate.Down(ctx, pool, migrations.FS); err != nil || !rolled {
			t.Fatalf("migrate.Down = %v, %v; want one more rolled back", rolled, err)
		}
	}
}
