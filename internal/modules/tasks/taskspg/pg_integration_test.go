package taskspg

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/tasks"
	taskmigrations "newmill-platform/internal/modules/tasks/migrations"
	"newmill-platform/internal/modules/tasks/taskssvc"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

var synthNow = time.Date(2026, 11, 23, 16, 0, 0, 0, time.UTC)

func newID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

type env struct {
	store                        *Store
	owner                        *pgxpool.Pool
	tenantA, tenantB             string
	admin, tech, vuser, disabled string
	adminB                       string
}

func addUser(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenant, id, role string, disabled bool) {
	t.Helper()
	if err := tenancy.WithTenant(ctx, pool, tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, synthetic, disabled_at)
			VALUES ($1::uuid, $2::uuid, 'synth-'||$1||'@example.invalid', 'SYNTH user', $3, 'SYNTH-unusable-hash', true,
			CASE WHEN $4 THEN now() END)`, id, tenant, role, disabled)
		return err
	}); err != nil {
		t.Fatalf("insert synthetic user: %v", err)
	}
}

// setup locks and resets the test database, applies core and this module,
// adds two synthetic tenants and their users, and returns a Store on a pool
// acting as newmill_app.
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
	merged, err := migrate.Merge(coremigrations.FS, taskmigrations.FS)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if err := migrate.Up(ctx, owner, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	e := env{owner: owner, tenantA: newID(t), tenantB: newID(t), admin: newID(t), tech: newID(t), vuser: newID(t),
		disabled: newID(t), adminB: newID(t)}
	for _, id := range []string{e.tenantA, e.tenantB} {
		if _, err := owner.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1::uuid, 'SYNTH-tasks', '{}'::jsonb, true)`, id); err != nil {
			t.Fatalf("insert synthetic tenant: %v", err)
		}
	}
	addUser(ctx, t, owner, e.tenantA, e.admin, "admin", false)
	addUser(ctx, t, owner, e.tenantA, e.tech, "maintenance_tech", false)
	addUser(ctx, t, owner, e.tenantA, e.vuser, "vendor", false)
	addUser(ctx, t, owner, e.tenantA, e.disabled, "front_desk", true)
	addUser(ctx, t, owner, e.tenantB, e.adminB, "admin", false)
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
	if e.store, err = New(app); err != nil {
		t.Fatal(err)
	}
	return e
}

func want(t *testing.T, what string, got, wantErr error) {
	t.Helper()
	if !errors.Is(got, wantErr) {
		t.Fatalf("%s: got %v, want %v", what, got, wantErr)
	}
}

func synthItem(tenant, id, ownerID string) tasks.Item {
	return tasks.Item{ID: id, TenantID: tenant, OwnerType: "property.unit", OwnerID: ownerID, Category: "plumbing",
		Title: "SYNTH drip", Priority: tasks.Normal, Status: tasks.Pending, Synthetic: true, CreatedAt: synthNow, UpdatedAt: synthNow}
}

func TestStoreLive(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	s, a, b := e.store, e.tenantA, e.tenantB

	// Vendors and members.
	v := tasks.Vendor{ID: newID(t), TenantID: a, Name: "SYNTH Pipes Co", Trade: "plumbing", Phone: "+12025550199", Synthetic: true, CreatedAt: synthNow}
	want(t, "insert vendor", s.InsertVendor(ctx, v, e.admin), nil)
	want(t, "insert vendor again", s.InsertVendor(ctx, v, ""), taskssvc.ErrDuplicate)
	vB := tasks.Vendor{ID: newID(t), TenantID: b, Name: "SYNTH Other Co", Synthetic: true, CreatedAt: synthNow}
	want(t, "insert vendor B", s.InsertVendor(ctx, vB, e.adminB), nil)
	_, err := s.GetVendor(ctx, a, vB.ID)
	want(t, "read B's vendor from A", err, taskssvc.ErrNotFound)
	v.Archived = true
	want(t, "archive vendor", s.UpdateVendor(ctx, v), nil)
	if got, err := s.GetVendor(ctx, a, v.ID); err != nil || !got.Archived || got.Name != v.Name {
		t.Fatalf("vendor read back %+v %v", got, err)
	}
	v.Archived = false
	want(t, "unarchive vendor", s.UpdateVendor(ctx, v), nil)
	want(t, "member: staff user", s.AddVendorMember(ctx, a, v.ID, e.tech, e.admin), taskssvc.ErrNotFound)
	want(t, "member: vendor user", s.AddVendorMember(ctx, a, v.ID, e.vuser, e.admin), nil)
	want(t, "member twice", s.AddVendorMember(ctx, a, v.ID, e.vuser, e.admin), taskssvc.ErrDuplicate)
	if got, err := s.VendorOf(ctx, a, e.vuser); err != nil || got != v.ID {
		t.Fatalf("vendor of %q %v", got, err)
	}
	if got, err := s.ListVendorMembers(ctx, a, v.ID); err != nil || len(got) != 1 {
		t.Fatalf("members %v %v", got, err)
	}

	// Items.
	if ok, err := s.StaffAssignable(ctx, a, e.tech); err != nil || !ok {
		t.Fatalf("tech assignable %v %v", ok, err)
	}
	for _, u := range []string{e.vuser, e.disabled} {
		if ok, _ := s.StaffAssignable(ctx, a, u); ok {
			t.Fatal("vendor-role or disabled user assignable")
		}
	}
	if ok, _ := s.StaffAssignable(ctx, b, e.tech); ok {
		t.Fatal("another tenant's user assignable")
	}
	p := synthItem(a, newID(t), "unit-1")
	p.Requester = tasks.Requester{Kind: tasks.RequesterCustomer, ID: "cust-1"}
	want(t, "insert pending", s.InsertItem(ctx, p), nil)
	got, err := s.GetItem(ctx, a, p.ID)
	if err != nil || got.Requester != p.Requester || got.Status != tasks.Pending || !got.Synthetic || !got.CreatedAt.Equal(synthNow) {
		t.Fatalf("item read back %+v %v", got, err)
	}
	_, err = s.GetItem(ctx, b, p.ID)
	want(t, "read A's item from B", err, taskssvc.ErrNotFound)

	appr := p
	appr.Status, appr.AssigneeVendorID, appr.UpdatedAt = tasks.Open, vB.ID, synthNow.Add(time.Minute)
	want(t, "assign B's vendor", s.UpdateItem(ctx, appr, tasks.Pending), taskssvc.ErrNotFound)
	appr.AssigneeVendorID = ""
	appr.AssigneeUserID = e.adminB
	want(t, "assign B's user", s.UpdateItem(ctx, appr, tasks.Pending), taskssvc.ErrNotFound)
	appr.AssigneeUserID = e.vuser
	want(t, "assign a vendor-role user directly", s.UpdateItem(ctx, appr, tasks.Pending), taskssvc.ErrNotFound)
	appr.AssigneeUserID = ""
	appr.AssigneeVendorID = v.ID
	want(t, "approve to vendor", s.UpdateItem(ctx, appr, tasks.Pending), nil)
	want(t, "stale update", s.UpdateItem(ctx, appr, tasks.Pending), taskssvc.ErrConflict)
	ghost := appr
	ghost.ID = newID(t)
	want(t, "update missing", s.UpdateItem(ctx, ghost, tasks.Open), taskssvc.ErrNotFound)

	at := synthNow.Add(48 * time.Hour)
	due := synthNow.Add(24 * time.Hour)
	sch := appr
	sch.Status, sch.ScheduledFor, sch.DueAt, sch.AssigneeVendorID, sch.AssigneeUserID = tasks.Scheduled, &at, &due, "", e.tech
	want(t, "schedule to tech", s.UpdateItem(ctx, sch, tasks.Open), nil)

	q := synthItem(a, newID(t), "unit-2")
	q.CreatedAt, q.UpdatedAt = synthNow.Add(time.Hour), synthNow.Add(time.Hour)
	want(t, "insert second", s.InsertItem(ctx, q), nil)
	other := synthItem(a, newID(t), "cust-9")
	other.OwnerType, other.Category = "customer", ""
	want(t, "insert other owner type", s.InsertItem(ctx, other), nil)

	list, err := s.ListItems(ctx, a, taskssvc.Filter{OwnerType: "property.unit"})
	if err != nil || len(list) != 2 || list[0].ID != q.ID {
		t.Fatalf("list newest first %+v %v", list, err)
	}
	list, _ = s.ListItems(ctx, a, taskssvc.Filter{AssigneeUserID: e.tech, OpenOnly: true, OldestFirst: true})
	if len(list) != 1 || list[0].ID != p.ID || list[0].ScheduledFor == nil || !list[0].ScheduledFor.Equal(at) {
		t.Fatalf("assigned list %+v", list)
	}
	before := synthNow.Add(30 * time.Hour)
	list, _ = s.ListItems(ctx, a, taskssvc.Filter{DueBefore: &before})
	if len(list) != 1 || list[0].ID != p.ID {
		t.Fatalf("due list %+v", list)
	}
	list, _ = s.ListItems(ctx, a, taskssvc.Filter{Statuses: []tasks.Status{tasks.Pending}})
	if len(list) != 2 {
		t.Fatalf("pending list %+v", list)
	}
	list, _ = s.ListItems(ctx, a, taskssvc.Filter{Requester: p.Requester})
	if len(list) != 1 || list[0].ID != p.ID {
		t.Fatalf("requester list %+v", list)
	}
	if list, _ = s.ListItems(ctx, b, taskssvc.Filter{}); len(list) != 0 {
		t.Fatalf("B sees A's items %+v", list)
	}

	// Comments and erasure.
	staff := tasks.Comment{ID: newID(t), TenantID: a, ItemID: p.ID, AuthorUserID: e.admin, Body: "SYNTH internal", Synthetic: true, CreatedAt: synthNow}
	want(t, "staff comment", s.InsertComment(ctx, staff), nil)
	mine := tasks.Comment{ID: newID(t), TenantID: a, ItemID: p.ID, AuthorRequester: p.Requester, Body: "SYNTH thanks",
		Shared: true, Synthetic: true, CreatedAt: synthNow.Add(time.Second)}
	want(t, "requester comment", s.InsertComment(ctx, mine), nil)
	cross := staff
	cross.ID, cross.TenantID = newID(t), b
	want(t, "comment on A's item as B", s.InsertComment(ctx, cross), taskssvc.ErrNotFound)
	cs, err := s.ListComments(ctx, a, p.ID, true)
	if err != nil || len(cs) != 1 || cs[0].ID != mine.ID {
		t.Fatalf("shared comments %+v %v", cs, err)
	}
	items, comments, err := s.EraseRequester(ctx, a, p.Requester, synthNow.Add(time.Hour))
	if err != nil || items != 1 || comments != 1 {
		t.Fatalf("erase %d %d %v", items, comments, err)
	}
	got, _ = s.GetItem(ctx, a, p.ID)
	if got.Requester != (tasks.Requester{}) {
		t.Fatalf("requester kept %+v", got)
	}
	cs, _ = s.ListComments(ctx, a, p.ID, false)
	if len(cs) != 2 || cs[1].Body != tasks.ErasedBody || cs[1].ErasedAt == nil || cs[0].Body != staff.Body {
		t.Fatalf("comments after erase %+v", cs)
	}

	// The app role may not delete, nor rewrite a comment's other columns.
	err = tenancy.WithTenant(ctx, s.pool, a, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM work_items WHERE id = $1::uuid`, p.ID)
		return err
	})
	if err == nil {
		t.Fatal("app role deleted a work item")
	}
	err = tenancy.WithTenant(ctx, s.pool, a, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE work_item_comments SET shared = true WHERE id = $1::uuid`, staff.ID)
		return err
	})
	if err == nil {
		t.Fatal("app role changed a comment's shared flag")
	}
	want(t, "remove member", s.RemoveVendorMember(ctx, a, e.vuser), nil)
	_, err = s.VendorOf(ctx, a, e.vuser)
	want(t, "vendor of after removal", err, taskssvc.ErrNotFound)
}
