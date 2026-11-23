package stpg

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/stafftime"
	stmigrations "newmill-platform/internal/modules/stafftime/migrations"
	"newmill-platform/internal/phiguard"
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
	var ownerOK, appOK bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_owner'),
		EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_app')`).Scan(&ownerOK, &appOK); err != nil {
		t.Fatalf("check roles: %v", err)
	}
	if !ownerOK || !appOK {
		t.Skip("roles newmill_owner and newmill_app are missing; run the dev setup before running integration tests")
	}
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset test database: %v", err)
	}
	t.Cleanup(func() { _ = testdb.Reset(context.WithoutCancel(ctx), pool) })
	return pool
}

func newID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatalf("new uuid: %v", err)
	}
	return id
}

func inTenant(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantID string, fn func(pgx.Tx) error) error {
	t.Helper()
	return tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error { return fn(tx) })
}

func TestStoreOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool := testPool(ctx, t)
	merged, err := migrate.Merge(coremigrations.FS, stmigrations.FS)
	if err != nil {
		t.Fatalf("merge migrations: %v", err)
	}
	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	tenantA, tenantB := newID(t), newID(t)
	for i, tenant := range []string{tenantA, tenantB} {
		if err := inTenant(ctx, t, pool, tenant, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
				tenant, []string{"SYNTH-time-a", "SYNTH-time-b"}[i])
			return err
		}); err != nil {
			t.Fatalf("tenant: %v", err)
		}
	}

	dir := users.NewMemoryStore()
	mk := func(tenant string, role authz.Role, name string) authz.Actor {
		a := authz.Actor{TenantID: tenant, UserID: newID(t), Role: role, MFAVerified: true}
		if err := dir.Create(ctx, users.User{ID: a.UserID, TenantID: tenant, Email: name + "@example.invalid",
			DisplayName: "SYNTH " + name, Role: role, PasswordHash: "SYNTH-not-a-hash", Synthetic: true}); err != nil {
			t.Fatal(err)
		}
		return a
	}
	adm, staff, admB := mk(tenantA, authz.RoleAdmin, "admin"), mk(tenantA, authz.RoleClinician, "staff"), mk(tenantB, authz.RoleAdmin, "adminb")

	now := time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)
	store := New(pool, true)
	svc, err := stafftime.New(stafftime.Deps{Store: store, Writer: audit.NewWriter(audit.NewMemoryStore()), Staff: dir,
		Now: func() time.Time { return now },
		Config: func(context.Context, string) (stafftime.Config, error) {
			return stafftime.Config{Pay: stafftime.Biweekly, Anchor: stafftime.Date(2026, 1, 4), Workweek: time.Sunday,
				OvertimeWeekly: 2400, Loc: time.UTC}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}

	// Five 9-hour days, then a forgotten clock-out closed by an edit.
	for d := 23; d <= 27; d++ {
		now = time.Date(2026, 11, d, 8, 0, 0, 0, time.UTC)
		if _, err := svc.ClockIn(ctx, staff, "SYNTH"); err != nil {
			t.Fatalf("clock in: %v", err)
		}
		if err := store.InsertPunch(ctx, stafftime.Punch{ID: newID(t), TenantID: tenantA, UserID: staff.UserID, In: now,
			Source: stafftime.SourceSelf, CreatedBy: staff.UserID, CreatedAt: now}, eventFor(adm, now)); !errors.Is(err, stafftime.ErrConflict) {
			t.Fatalf("second open punch: %v", err)
		}
		now = now.Add(9 * time.Hour)
		if _, err := svc.ClockOut(ctx, staff, ""); err != nil {
			t.Fatalf("clock out: %v", err)
		}
	}
	now = time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	open, err := svc.ClockIn(ctx, staff, "")
	if err != nil {
		t.Fatal(err)
	}
	now = time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	if _, err := svc.EditPunch(ctx, adm, open.ID, open.In, open.In.Add(4*time.Hour), "SYNTH forgot to clock out"); err != nil {
		t.Fatalf("edit: %v", err)
	}
	// A stale edit (old times no longer match) changes nothing.
	if err := store.EditPunch(ctx, stafftime.Edit{ID: newID(t), TenantID: tenantA, PunchID: open.ID, By: adm.UserID, At: now,
		Reason: "SYNTH stale", OldIn: open.In, NewIn: open.In, NewOut: open.In.Add(time.Hour)}, eventFor(adm, now)); !errors.Is(err, stafftime.ErrConflict) {
		t.Fatalf("stale edit: %v", err)
	}

	if _, err := svc.Submit(ctx, staff, "2026-11-22"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Approve(ctx, adm, staff.UserID, "2026-11-22"); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetPerson(ctx, adm, staff.UserID, "SYNTH-7"); err != nil {
		t.Fatal(err)
	}
	x, b, err := svc.Export(ctx, adm, "2026-11-22")
	if err != nil || x.Rows != 2 {
		t.Fatalf("export: %+v %v", x, err)
	}
	if !strings.Contains(string(b), "SYNTH-7,SYNTH staff,2026-11-22,2026-12-05,2026-11-22,40.00,5.00,45.00\r\n") ||
		!strings.Contains(string(b), "SYNTH-7,SYNTH staff,2026-11-22,2026-12-05,2026-11-29,4.00,0.00,4.00\r\n") {
		t.Fatalf("csv:\n%s", b)
	}
	y, _, err := svc.ExportAgain(ctx, adm, x.ID)
	if err != nil || y.ReexportOf != x.ID || y.SHA256 != x.SHA256 {
		t.Fatalf("again: %+v %v", y, err)
	}
	ts, err := svc.Timesheet(ctx, adm, staff.UserID, "2026-11-22")
	if err != nil || ts.Status != stafftime.StatusApproved || ts.ApprovedBy != adm.UserID || ts.Overtime != 300 {
		t.Fatalf("sheet: %+v %v", ts, err)
	}

	// Another business sees none of it.
	if _, _, err := svc.ExportAgain(ctx, admB, x.ID); phiguard.ClientOf(err).Code != phiguard.ErrNotFound {
		t.Fatalf("cross-tenant export: %v", err)
	}
	if _, err := svc.EditPunch(ctx, admB, open.ID, open.In, open.In.Add(time.Hour), "SYNTH"); phiguard.ClientOf(err).Code != phiguard.ErrNotFound {
		t.Fatalf("cross-tenant punch: %v", err)
	}
	if rows, err := svc.Summary(ctx, admB, "2026-11-22"); err != nil || len(rows) != 1 || rows[0].HasTime {
		t.Fatalf("cross-tenant summary: %+v %v", rows, err)
	}

	// Every write left its audit record; every row is synthetic.
	var pending int
	if err := inTenant(ctx, t, pool, tenantA, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM audit_outbox WHERE tenant_id = $1 AND delivered_at IS NULL`, tenantA).Scan(&pending)
	}); err != nil || pending != 17 { // 6 in, 5 out, edit, submit, approve, person, 2 exports
		t.Fatalf("pending audit %d, %v", pending, err)
	}
	for _, table := range []string{"stafftime_punches", "stafftime_punch_edits", "stafftime_timesheets", "stafftime_people", "stafftime_exports"} {
		var notSynthetic, all int
		if err := inTenant(ctx, t, pool, tenantA, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE NOT synthetic), count(*) FROM `+pgx.Identifier{table}.Sanitize()).Scan(&notSynthetic, &all)
		}); err != nil || notSynthetic != 0 || all == 0 {
			t.Fatalf("%s: %d not synthetic of %d, %v", table, notSynthetic, all, err)
		}
	}

	// The app role cannot change an edit or an export, or delete anything.
	for _, stmt := range []string{
		`UPDATE stafftime_punch_edits SET reason = 'SYNTH'`,
		`UPDATE stafftime_exports SET rows = 0`,
		`UPDATE stafftime_punches SET user_id = gen_random_uuid()`,
		`DELETE FROM stafftime_punches`,
		`DELETE FROM stafftime_timesheets`,
	} {
		err := inTenant(ctx, t, pool, tenantA, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SET LOCAL ROLE newmill_app`); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, stmt)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("%s: %v", stmt, err)
		}
	}

	// Down removes the module's tables.
	stOnly, err := migrate.Merge(coremigrations.FS, stmigrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Down(ctx, pool, stOnly); err != nil {
		t.Fatalf("down: %v", err)
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE tablename LIKE 'stafftime\_%'`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("tables left after down: %d %v", left, err)
	}
}

func eventFor(a authz.Actor, at time.Time) audit.Event {
	return audit.Event{TenantID: a.TenantID, ActorUserID: a.UserID, Action: "stafftime.test", ObjectType: "stafftime.test",
		Outcome: "allowed", Source: "test", At: at.UTC()}
}
