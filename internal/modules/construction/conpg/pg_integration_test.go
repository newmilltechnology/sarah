package conpg

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/construction"
	conmigrations "newmill-platform/internal/modules/construction/migrations"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

// testPools returns the owner's pool, which migrates, and a pool that runs
// as newmill_app, so the test meets the app's grants and row security.
func testPools(ctx context.Context, t *testing.T) (owner, app *pgxpool.Pool) {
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
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("parse test DSN")
	}
	cfg.ConnConfig.RuntimeParams["role"] = "newmill_app"
	app, err = pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal("app pool")
	}
	t.Cleanup(app.Close)
	return pool, app
}

func newID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatalf("new uuid: %v", err)
	}
	return id
}

func TestStoreOverPostgres(t *testing.T) {
	ctx := context.Background()
	owner, app := testPools(ctx, t)
	merged, err := migrate.Merge(coremigrations.FS, conmigrations.FS)
	if err != nil {
		t.Fatalf("merge migrations: %v", err)
	}
	if err := migrate.Up(ctx, owner, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	tenantA, tenantB := newID(t), newID(t)
	for i, tenant := range []string{tenantA, tenantB} {
		if err := tenancy.WithTenant(ctx, owner, tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
				tenant, []string{"SYNTH-build-a", "SYNTH-build-b"}[i])
			return err
		}); err != nil {
			t.Fatalf("tenant: %v", err)
		}
	}
	mk := func(tenant string, r authz.Role) authz.Actor {
		return authz.Actor{TenantID: tenant, UserID: newID(t), Role: r, MFAVerified: true}
	}
	office, crewA, crewB, officeB := mk(tenantA, authz.RoleAdmin), mk(tenantA, authz.RoleFrontDesk), mk(tenantA, authz.RoleMaintenanceTech), mk(tenantB, authz.RoleAdmin)

	now := time.Date(2026, 11, 30, 15, 0, 0, 0, time.UTC)
	store := New(app, true)
	svc, err := construction.New(construction.Deps{Store: store, Writer: audit.NewWriter(audit.NewMemoryStore()),
		FieldKey: bytes.Repeat([]byte{9}, 32), Crew: construction.DefaultCrew,
		Location: func(context.Context, string) (*time.Location, error) { return time.UTC, nil },
		Now:      func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	code := func(err error) string {
		var ce interface{ Error() string }
		if errors.As(err, &ce) {
			return ce.Error()
		}
		return ""
	}

	site, err := svc.CreateSite(ctx, office, construction.SiteInput{Name: "SYNTH Lakeside", Info: construction.SiteInfo{Hospital: "SYNTH General"}})
	if err != nil {
		t.Fatalf("create site: %v", err)
	}
	if _, err := svc.CreateSite(ctx, office, construction.SiteInput{Name: "synth LAKESIDE"}); !errors.Is(err, construction.ErrConflict) {
		t.Fatalf("duplicate site: %v", err)
	}
	if _, err := svc.CreateSite(ctx, officeB, construction.SiteInput{Name: "SYNTH Lakeside"}); err != nil {
		t.Fatalf("same name, other business: %v", err)
	}
	if _, err := svc.SetLeads(ctx, office, site.ID, []construction.Lead{{UserID: crewB.UserID, Position: construction.PositionSafetyRep}}); err != nil {
		t.Fatalf("leads: %v", err)
	}
	got, err := svc.Site(ctx, crewA, site.ID)
	if err != nil || got.Info.Hospital != "SYNTH General" || len(got.Leads) != 1 {
		t.Fatalf("site %v %+v", err, got)
	}
	if _, err := svc.Site(ctx, officeB, site.ID); !errors.Is(err, construction.ErrNotFound) {
		t.Fatalf("other business reads site: %v", err)
	}
	var raw []byte
	if err := tenancy.WithTenant(ctx, owner, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT info_enc FROM construction_sites WHERE id = $1`, site.ID).Scan(&raw)
	}); err != nil || bytes.Contains(raw, []byte("SYNTH")) {
		t.Fatalf("info not sealed: %v", err)
	}

	in := construction.LogInput{SiteID: site.ID, Date: "2026-11-30", Status: construction.LogSaved, Weather: []string{"Snow"},
		Text: construction.LogText{Work: "SYNTH framing", Tomorrow: "SYNTH roof", Tools: []string{"SYNTH drill"}}}
	l, err := svc.CreateLog(ctx, crewA, in)
	if err != nil {
		t.Fatalf("create log: %v", err)
	}
	if _, err := svc.CreateLog(ctx, crewA, in); !errors.Is(err, construction.ErrConflict) {
		t.Fatalf("second log: %v", err)
	}
	in.Text.Work = "SYNTH framing and roof"
	up, err := svc.UpdateLog(ctx, crewA, l.ID, 1, in)
	if err != nil || up.Version != 2 {
		t.Fatalf("update: %v %+v", err, up)
	}
	if _, err := svc.UpdateLog(ctx, crewA, l.ID, 1, in); !errors.Is(err, construction.ErrConflict) {
		t.Fatalf("stale update: %v", err)
	}
	// A stale version at the store (the service read raced) is a conflict too.
	row, _ := store.GetLog(ctx, tenantA, l.ID)
	if err := store.UpdateLog(ctx, row, nil, audit.Event{TenantID: tenantA, ActorUserID: crewA.UserID, Action: "construction.log.update",
		ObjectType: "construction.log", ObjectID: l.ID, Outcome: "allowed", Source: "construction", At: now}); !errors.Is(err, construction.ErrConflict) {
		t.Fatalf("store stale: %v", err)
	}
	revs, err := svc.Revisions(ctx, office, l.ID)
	if err != nil || len(revs) != 1 || revs[0].Text.Work != "SYNTH framing" {
		t.Fatalf("revisions %v %+v", err, revs)
	}
	logs, err := svc.Logs(ctx, office, construction.LogFilter{SiteID: site.ID, From: "2026-11-01", To: "2026-11-30"})
	if err != nil || len(logs) != 1 || logs[0].Text.Tools[0] != "SYNTH drill" {
		t.Fatalf("logs %v %+v", err, logs)
	}

	c, err := svc.FileCheck(ctx, crewA, construction.CheckInput{SiteID: site.ID, Date: "2026-11-30", TalkHeld: true, TalkTopic: "SYNTH ladders",
		Incident: construction.IncidentNone, Hazards: []construction.HazardInput{
			{Kind: "Working at heights", Severity: construction.SeverityHigh, Action: "SYNTH harness"},
			{Kind: "SYNTH wasp nest", Severity: construction.SeverityLow}}})
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	rc, err := svc.Check(ctx, crewB, c.ID)
	if err != nil || len(rc.Hazards) != 2 || rc.Hazards[0].Action != "SYNTH harness" || !rc.Hazards[1].Custom {
		t.Fatalf("read check %v %+v", err, rc)
	}
	checks, err := svc.Checks(ctx, crewB, site.ID, "", "")
	if err != nil || len(checks) != 1 {
		t.Fatalf("checks %v %d", err, len(checks))
	}
	if _, err := svc.ClearHazard(ctx, crewB, c.Hazards[0].ID); err != nil {
		t.Fatalf("clear by safety rep: %v", err)
	}
	if _, err := svc.ClearHazard(ctx, office, c.Hazards[0].ID); !errors.Is(err, construction.ErrConflict) {
		t.Fatalf("clear twice: %s", code(err))
	}
	n, err := svc.PostNote(ctx, crewB, "", "SYNTH all sites: meeting Friday")
	if err != nil {
		t.Fatalf("note: %v", err)
	}
	if _, err := svc.PostNote(ctx, crewB, site.ID, "SYNTH this site"); err != nil {
		t.Fatalf("site note: %v", err)
	}
	b, err := svc.Board(ctx, crewB, site.ID)
	if err != nil || len(b.Logs) != 1 || b.Logs[0].Tomorrow != "SYNTH roof" || len(b.Hazards) != 1 || len(b.Notes) != 2 {
		t.Fatalf("board %v %+v", err, b)
	}
	if err := svc.RemoveNote(ctx, office, n.ID); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := svc.RemoveNote(ctx, office, n.ID); !errors.Is(err, construction.ErrConflict) {
		t.Fatalf("remove twice: %v", err)
	}
	b, _ = svc.Board(ctx, crewB, "")
	if len(b.Notes) != 1 {
		t.Fatalf("notes after remove %+v", b.Notes)
	}
	// Business B sees none of A's records.
	if b2, err := svc.Board(ctx, officeB, ""); err != nil || len(b2.Logs)+len(b2.Hazards)+len(b2.Notes) != 0 {
		t.Fatalf("other business board %v %+v", err, b2)
	}
	// The app may not delete.
	if err := tenancy.WithTenant(ctx, app, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM construction_notes WHERE id = $1`, n.ID)
		return err
	}); err == nil {
		t.Fatal("app deleted a note")
	}
	// Each write saved its audit record in the outbox.
	var pending int
	if err := tenancy.WithTenant(ctx, owner, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM audit_outbox WHERE tenant_id = $1`, tenantA).Scan(&pending)
	}); err != nil || pending == 0 {
		t.Fatalf("outbox %v %d", err, pending)
	}
}
