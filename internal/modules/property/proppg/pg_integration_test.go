package proppg

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/property"
	propmigrations "newmill-platform/internal/modules/property/migrations"
	"newmill-platform/internal/modules/property/propsvc"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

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
	userA            string
}

// setup locks and resets the test database, applies core and this module,
// adds two synthetic tenants and a synthetic admin, and returns a Store on a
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
	merged, err := migrate.Merge(coremigrations.FS, propmigrations.FS)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if err := migrate.Up(ctx, owner, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	e := env{owner: owner, tenantA: newID(t), tenantB: newID(t), userA: newID(t)}
	for _, id := range []string{e.tenantA, e.tenantB} {
		if _, err := owner.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1::uuid, 'SYNTH-property', '{}'::jsonb, true)`, id); err != nil {
			t.Fatalf("insert synthetic tenant: %v", err)
		}
	}
	if err := tenancy.WithTenant(ctx, owner, e.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, synthetic)
			VALUES ($1::uuid, $2::uuid, 'synth-admin@example.invalid', 'SYNTH admin', 'admin', 'SYNTH-unusable-hash', true)`, e.userA, e.tenantA)
		return err
	}); err != nil {
		t.Fatalf("insert synthetic user: %v", err)
	}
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
	key := bytes.Repeat([]byte{0x5a}, 32) // a synthetic test key, not a real one
	e.store, err = New(app, key)
	if err != nil {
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

func TestStoreLive(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	s, a, b := e.store, e.tenantA, e.tenantB

	// Properties and units.
	propID, unitID, unit2 := newID(t), newID(t), newID(t)
	want(t, "insert property", s.InsertProperty(ctx, synthProperty(a, propID), e.userA), nil)
	want(t, "insert property again", s.InsertProperty(ctx, synthProperty(a, propID), ""), propsvc.ErrDuplicate)
	p := synthProperty(a, propID)
	p.Name, p.Archived = "SYNTH Mill Court East", true
	want(t, "update property", s.UpdateProperty(ctx, p), nil)
	got, err := s.GetProperty(ctx, a, propID)
	want(t, "get property", err, nil)
	if got.Name != p.Name || !got.Archived || !got.Synthetic {
		t.Fatalf("property read back %+v", got)
	}
	_, err = s.GetProperty(ctx, b, propID)
	want(t, "other tenant's property", err, propsvc.ErrNotFound)
	if ps, _ := s.ListProperties(ctx, b); len(ps) != 0 {
		t.Fatal("tenant B sees tenant A's properties")
	}
	want(t, "unit", s.InsertUnit(ctx, synthUnit(a, propID, unitID, "2B"), e.userA), nil)
	want(t, "unit same label", s.InsertUnit(ctx, synthUnit(a, propID, unit2, "2B"), ""), propsvc.ErrDuplicate)
	want(t, "unit 3C", s.InsertUnit(ctx, synthUnit(a, propID, unit2, "3C"), ""), nil)
	want(t, "unit on missing property", s.InsertUnit(ctx, synthUnit(a, newID(t), newID(t), "9Z"), ""), propsvc.ErrNotFound)
	if us, err := s.ListUnits(ctx, a, propID); err != nil || len(us) != 2 || us[0].Label != "2B" || us[0].MarketRent != payments.Dollars(150000) {
		t.Fatalf("list units %v %+v", err, us)
	}

	// Residents.
	r1, r2 := newID(t), newID(t)
	want(t, "resident 1", s.InsertResident(ctx, synthResident(a, r1, "SYNTH Ada"), e.userA), nil)
	want(t, "resident 2", s.InsertResident(ctx, synthResident(a, r2, "SYNTH Bo"), ""), nil)
	res := synthResident(a, r2, "SYNTH Bo")
	res.SMSOK = false
	want(t, "update resident", s.UpdateResident(ctx, res), nil)
	if rr, _ := s.GetResident(ctx, a, r2); rr.SMSOK {
		t.Fatal("resident update not stored")
	}
	want(t, "update other tenant's resident", s.UpdateResident(ctx, synthResident(b, r2, "SYNTH Bo")), propsvc.ErrNotFound)

	// Leases: residents kept in order, one active lease per unit, unit status follows.
	l1, l2 := newID(t), newID(t)
	want(t, "lease", s.InsertLease(ctx, synthLease(a, unitID, l1, r2, r1), e.userA), nil)
	want(t, "lease unknown resident", s.InsertLease(ctx, synthLease(a, unitID, newID(t), newID(t)), ""), propsvc.ErrNotFound)
	gl, err := s.GetLease(ctx, a, l1)
	want(t, "get lease", err, nil)
	if len(gl.ResidentIDs) != 2 || gl.ResidentIDs[0] != r2 || gl.Rent != payments.Dollars(150000) || gl.Status != property.Draft || gl.End != nil {
		t.Fatalf("lease read back %+v", gl)
	}
	want(t, "activate", s.ActivateLease(ctx, a, l1), nil)
	want(t, "activate twice", s.ActivateLease(ctx, a, l1), propsvc.ErrConflict)
	if u, _ := s.GetUnit(ctx, a, unitID); u.Status != property.Occupied {
		t.Fatalf("unit status %q after activate", u.Status)
	}
	want(t, "second lease draft", s.InsertLease(ctx, synthLease(a, unitID, l2, r1), ""), nil)
	want(t, "second active lease", s.ActivateLease(ctx, a, l2), propsvc.ErrConflict)
	active := synthLease(a, unitID, newID(t), r1)
	active.Status = property.Active
	want(t, "insert active over active", s.InsertLease(ctx, active, ""), propsvc.ErrConflict)
	if ls, _ := s.ListLeases(ctx, a, unitID); len(ls) != 2 {
		t.Fatalf("list leases %d", len(ls))
	}
	if ls, _ := s.ActiveLeases(ctx, a); len(ls) != 1 || ls[0].ID != l1 {
		t.Fatalf("active leases %+v", ls)
	}

	// Ledger: one rent per period, voids, payments, refunds.
	rent := property.Charge{ID: newID(t), TenantID: a, LeaseID: l1, Kind: property.RentCharge, Period: "2026-11",
		Amount: payments.Dollars(150000), DueOn: day(2026, 11, 1), Synthetic: true, CreatedAt: synthNow}
	want(t, "rent", s.InsertCharge(ctx, rent, ""), nil)
	again := rent
	again.ID = newID(t)
	want(t, "rent twice", s.InsertCharge(ctx, again, ""), propsvc.ErrDuplicate)
	want(t, "void", s.VoidCharge(ctx, a, rent.ID, e.userA, synthNow), nil)
	want(t, "void twice", s.VoidCharge(ctx, a, rent.ID, "", synthNow), propsvc.ErrAlreadyVoided)
	want(t, "rent after void", s.InsertCharge(ctx, again, ""), nil)
	if c, _ := s.GetCharge(ctx, a, rent.ID); !c.Voided || c.VoidedAt == nil || !c.DueOn.Equal(day(2026, 11, 1)) {
		t.Fatalf("voided charge %+v", c)
	}
	pay := property.Payment{ID: newID(t), TenantID: a, LeaseID: l1, ResidentID: r1, Amount: payments.Dollars(100000),
		Method: payments.Card, Status: payments.Pending, IdempotencyKey: "SYNTH-key-1", Synthetic: true, CreatedAt: synthNow, UpdatedAt: synthNow}
	want(t, "payment", s.InsertPayment(ctx, pay, "fake", e.userA), nil)
	dup := pay
	dup.ID = newID(t)
	want(t, "same idempotency key", s.InsertPayment(ctx, dup, "fake", ""), propsvc.ErrDuplicate)
	_, err = s.AddRefund(ctx, propsvc.Refund{ID: newID(t), TenantID: a, PaymentID: pay.ID, Amount: payments.Dollars(1), IdempotencyKey: "SYNTH-r0", At: synthNow})
	want(t, "refund pending", err, propsvc.ErrNotRefundable)
	fp, err := s.FinishPayment(ctx, a, pay.ID, payments.Succeeded, "SYNTH-ref-1", "", synthNow)
	want(t, "finish", err, nil)
	if fp.Status != payments.Succeeded || fp.ProcessorRef != "SYNTH-ref-1" {
		t.Fatalf("finished %+v", fp)
	}
	_, err = s.FinishPayment(ctx, a, pay.ID, payments.Failed, "", "", synthNow)
	want(t, "finish twice", err, propsvc.ErrNotPending)
	refund := propsvc.Refund{ID: newID(t), TenantID: a, PaymentID: pay.ID, Amount: payments.Dollars(40000), IdempotencyKey: "SYNTH-r1", By: e.userA, At: synthNow}
	rp, err := s.AddRefund(ctx, refund)
	want(t, "refund", err, nil)
	if rp.Status != payments.PartlyRefunded || rp.Refunded != payments.Dollars(40000) {
		t.Fatalf("after refund %+v", rp)
	}
	refund.ID = newID(t)
	_, err = s.AddRefund(ctx, refund)
	want(t, "refund same key", err, propsvc.ErrDuplicate)
	_, err = s.AddRefund(ctx, propsvc.Refund{ID: newID(t), TenantID: a, PaymentID: pay.ID, Amount: payments.Dollars(60001), IdempotencyKey: "SYNTH-r2", At: synthNow})
	want(t, "refund too large", err, propsvc.ErrRefundTooLarge)
	rp, err = s.AddRefund(ctx, propsvc.Refund{ID: newID(t), TenantID: a, PaymentID: pay.ID, Amount: payments.Dollars(60000), IdempotencyKey: "SYNTH-r3", At: synthNow})
	want(t, "refund rest", err, nil)
	if rp.Status != payments.Refunded {
		t.Fatalf("status %q after full refund", rp.Status)
	}
	cash := property.Payment{ID: newID(t), TenantID: a, LeaseID: l1, Amount: payments.Dollars(50000), Method: payments.Cash,
		Status: payments.Pending, IdempotencyKey: "SYNTH-key-2", Synthetic: true, CreatedAt: synthNow, UpdatedAt: synthNow}
	want(t, "cash", s.InsertPayment(ctx, cash, "", ""), nil)
	_, err = s.FinishPayment(ctx, a, cash.ID, payments.Succeeded, "", "", synthNow)
	want(t, "finish cash", err, nil)
	cs, ps, err := s.Ledger(ctx, a, l1)
	want(t, "ledger", err, nil)
	if len(cs) != 2 || len(ps) != 2 {
		t.Fatalf("ledger %d charges %d payments", len(cs), len(ps))
	}
	if bal, err := property.Balance(cs, ps); err != nil || bal != payments.Dollars(100000) {
		t.Fatalf("balance %+v %v", bal, err)
	}
	if cs, ps, _ := s.Ledger(ctx, b, l1); len(cs)+len(ps) != 0 {
		t.Fatal("tenant B sees tenant A's ledger")
	}

	// Ending the active lease frees the unit.
	want(t, "end", s.EndLease(ctx, a, l1, day(2026, 12, 31)), nil)
	want(t, "end twice", s.EndLease(ctx, a, l1, day(2026, 12, 31)), propsvc.ErrConflict)
	if u, _ := s.GetUnit(ctx, a, unitID); u.Status != property.Vacant {
		t.Fatalf("unit status %q after end", u.Status)
	}
	if gl, _ := s.GetLease(ctx, a, l1); gl.Status != property.Ended || gl.EndedOn == nil || !gl.EndedOn.Equal(day(2026, 12, 31)) {
		t.Fatalf("ended lease %+v", gl)
	}
	want(t, "activate after end", s.ActivateLease(ctx, a, l2), nil)

	// Maintenance requests: moves are checked against the stored status.
	req := property.Request{ID: newID(t), TenantID: a, UnitID: unitID, ResidentID: r1, Category: property.Plumbing,
		Priority: property.Normal, Summary: "SYNTH dripping tap", Status: property.Open, Synthetic: true, CreatedAt: synthNow, UpdatedAt: synthNow}
	want(t, "request", s.InsertRequest(ctx, req, e.userA), nil)
	at := synthNow.Add(48 * 3600e9)
	moved := req
	moved.Status, moved.ScheduledFor, moved.UpdatedAt = property.Scheduled, &at, synthNow
	want(t, "schedule", s.UpdateRequest(ctx, moved, property.Open), nil)
	want(t, "stale move", s.UpdateRequest(ctx, moved, property.Open), propsvc.ErrConflict)
	gone := moved
	gone.ID = newID(t)
	want(t, "move missing", s.UpdateRequest(ctx, gone, property.Scheduled), propsvc.ErrNotFound)
	done := moved
	done.Status, done.ScheduledFor, done.ClosedAt = property.Done, nil, &at
	want(t, "done", s.UpdateRequest(ctx, done, property.Scheduled), nil)
	if rs, _ := s.ListRequests(ctx, a, true); len(rs) != 0 {
		t.Fatalf("open requests %d", len(rs))
	}
	if rs, _ := s.ListRequests(ctx, a, false); len(rs) != 1 || rs[0].Status != property.Done || rs[0].ClosedAt == nil {
		t.Fatalf("all requests %+v", rs)
	}

	// Request flow v2: vendors, assignees checked against the tenant.
	vendor := property.Vendor{ID: newID(t), TenantID: a, Name: "SYNTH Pipes Co", Trade: property.Plumbing, Synthetic: true, CreatedAt: synthNow}
	want(t, "vendor", s.InsertVendor(ctx, vendor, e.userA), nil)
	vendorB := property.Vendor{ID: newID(t), TenantID: b, Name: "SYNTH B Co", Trade: property.OtherCategory, Synthetic: true, CreatedAt: synthNow}
	want(t, "vendor b", s.InsertVendor(ctx, vendorB, ""), nil)
	vendor.Archived = true
	want(t, "archive vendor", s.UpdateVendor(ctx, vendor), nil)
	if got, err := s.GetVendor(ctx, a, vendor.ID); err != nil || !got.Archived {
		t.Fatalf("vendor %+v %v", got, err)
	}
	if vs, _ := s.ListVendors(ctx, a); len(vs) != 1 {
		t.Fatalf("vendors %d", len(vs))
	}
	if ok, err := s.StaffAssignable(ctx, a, e.userA); err != nil || !ok {
		t.Fatalf("admin assignable %v %v", ok, err)
	}
	if ok, _ := s.StaffAssignable(ctx, b, e.userA); ok {
		t.Fatal("another tenant's user assignable")
	}
	pend := property.Request{ID: newID(t), TenantID: a, UnitID: unitID, Category: property.Plumbing, Priority: property.Normal,
		Summary: "SYNTH drip", Status: property.Pending, Synthetic: true, CreatedAt: synthNow, UpdatedAt: synthNow}
	want(t, "pending request", s.InsertRequest(ctx, pend, e.userA), nil)
	appr := pend
	appr.Status, appr.AssigneeVendorID = property.Open, vendorB.ID
	want(t, "assign other tenant's vendor", s.UpdateRequest(ctx, appr, property.Pending), propsvc.ErrNotFound)
	appr.AssigneeVendorID = vendor.ID
	want(t, "approve to vendor", s.UpdateRequest(ctx, appr, property.Pending), nil)
	re := appr
	re.AssigneeVendorID, re.AssigneeUserID = "", e.userA
	want(t, "reassign to staff", s.UpdateRequest(ctx, re, property.Open), nil)
	if got, err := s.GetRequest(ctx, a, re.ID); err != nil || got.AssigneeUserID != e.userA || got.AssigneeVendorID != "" {
		t.Fatalf("reassigned %+v %v", got, err)
	}
	dec := property.Request{ID: newID(t), TenantID: a, UnitID: unitID, Category: property.Pest, Priority: property.Low,
		Summary: "SYNTH ants", Status: property.Pending, Synthetic: true, CreatedAt: synthNow, UpdatedAt: synthNow}
	want(t, "pending request 2", s.InsertRequest(ctx, dec, e.userA), nil)
	dec.Status, dec.DeclineReason, dec.ClosedAt = property.Declined, "SYNTH resident to handle", &at
	want(t, "decline", s.UpdateRequest(ctx, dec, property.Pending), nil)
	if got, _ := s.GetRequest(ctx, a, dec.ID); got.DeclineReason != dec.DeclineReason {
		t.Fatalf("decline reason %q", got.DeclineReason)
	}
	em := property.Request{ID: newID(t), TenantID: a, UnitID: unitID, Category: property.Plumbing, Priority: property.Urgent,
		Summary: "SYNTH flood", Status: property.Open, Emergency: true, AssigneeUserID: newID(t), Synthetic: true, CreatedAt: synthNow, UpdatedAt: synthNow}
	want(t, "unknown staff", s.InsertRequest(ctx, em, e.userA), propsvc.ErrNotFound)

	// Documents: sealed at rest, opened and checked on read.
	content := []byte("SYNTH lease text\n")
	doc := synthDocument(a, l1, newID(t), content)
	want(t, "document", s.InsertDocument(ctx, doc, content, e.userA), nil)
	var stored []byte
	if err := tenancy.WithTenant(ctx, e.owner, a, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT content_enc FROM property_documents WHERE id = $1::uuid`, doc.ID).Scan(&stored)
	}); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stored, content) {
		t.Fatal("document stored in plain")
	}
	gd, gc, err := s.GetDocument(ctx, a, doc.ID)
	want(t, "get document", err, nil)
	if !bytes.Equal(gc, content) || gd.SHA256 != doc.SHA256 {
		t.Fatal("document read back differs")
	}
	if ds, _ := s.ListDocuments(ctx, a, property.OwnerLease, l1); len(ds) != 1 {
		t.Fatalf("list documents %d", len(ds))
	}
	_, _, err = s.GetDocument(ctx, b, doc.ID)
	want(t, "other tenant's document", err, propsvc.ErrNotFound)
	// Sealed bytes moved onto another row do not open: the aad binds them.
	other := synthDocument(a, l1, newID(t), content)
	want(t, "second document", s.InsertDocument(ctx, other, content, ""), nil)
	if err := tenancy.WithTenant(ctx, e.owner, a, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE property_documents SET content_enc = $1 WHERE id = $2::uuid`, stored, other.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.GetDocument(ctx, a, other.ID); err == nil {
		t.Fatal("moved sealed bytes opened")
	}
}
