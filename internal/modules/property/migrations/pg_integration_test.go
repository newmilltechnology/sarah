package migrations

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

func uuid(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// setup locks and resets the test database, applies core and this module,
// adds two synthetic tenants, and returns the owner pool and a pool acting
// as newmill_app.
func setup(ctx context.Context, t *testing.T) (owner, app *pgxpool.Pool, fsys func() error, tenantA, tenantB string) {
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
	merged, err := migrate.Merge(coremigrations.FS, FS)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if err := migrate.Up(ctx, owner, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	tenantA, tenantB = uuid(t), uuid(t)
	for _, id := range []string{tenantA, tenantB} {
		if _, err := owner.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1::uuid, 'SYNTH-property', '{}'::jsonb, true)`, id); err != nil {
			t.Fatalf("insert synthetic tenant: %v", err)
		}
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("NEWMILL_TEST_DB_DSN could not be parsed as a connection string")
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, `SET ROLE newmill_app`)
		return err
	}
	app, err = pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	t.Cleanup(app.Close)
	return owner, app, func() error {
		for i := 0; i < 13; i++ {
			if _, err := migrate.Down(ctx, owner, merged); err != nil {
				return err
			}
		}
		return nil
	}, tenantA, tenantB
}

func exec(ctx context.Context, pool *pgxpool.Pool, tenantID, sql string, args ...any) error {
	return tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	})
}

func TestPropertyTablesLive(t *testing.T) {
	ctx := context.Background()
	_, app, _, a, b := setup(ctx, t)
	prop, unit, res, lease := uuid(t), uuid(t), uuid(t), uuid(t)
	mustOK := func(what, sql string, args ...any) {
		t.Helper()
		if err := exec(ctx, app, a, sql, args...); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	mustFail := func(what, tenant, sql string, args ...any) {
		t.Helper()
		if err := exec(ctx, app, tenant, sql, args...); err == nil {
			t.Errorf("%s: accepted", what)
		}
	}
	mustOK("property", `INSERT INTO properties (id, tenant_id, name, street, city, kind, synthetic) VALUES ($1, $2, 'SYNTH Court', '1 Example Way', 'Testville', 'residential', true)`, prop, a)
	mustOK("unit", `INSERT INTO property_units (id, tenant_id, property_id, label, bedrooms, bathrooms, half_baths, square_feet, market_rent_cents, currency, status, synthetic)
		VALUES ($1, $2, $3, '2B', 2, 1, 0, 900, 150000, 'USD', 'vacant', true)`, unit, a, prop)
	mustOK("resident", `INSERT INTO property_residents (id, tenant_id, first_name, last_name, email, email_ok, synthetic) VALUES ($1, $2, 'SYNTH Ada', 'Example', 'synth-ada@example.com', true, true)`, res, a)
	mustFail("non-synthetic resident", a, `INSERT INTO property_residents (id, tenant_id, first_name, last_name, synthetic) VALUES ($1, $2, 'SYNTH', 'X', false)`, uuid(t), a)
	mustFail("sms_ok without phone", a, `INSERT INTO property_residents (id, tenant_id, first_name, last_name, sms_ok, synthetic) VALUES ($1, $2, 'SYNTH', 'X', true, true)`, uuid(t), a)
	// Tenant B cannot point at tenant A's property, nor see it.
	mustFail("cross-tenant unit", b, `INSERT INTO property_units (id, tenant_id, property_id, label, bedrooms, bathrooms, half_baths, square_feet, market_rent_cents, currency, status, synthetic)
		VALUES ($1, $2, $3, '9Z', 0, 0, 0, 0, 0, 'USD', 'vacant', true)`, uuid(t), b, prop)
	var n int
	if err := tenancy.WithTenant(ctx, app, b, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM properties`).Scan(&n)
	}); err != nil || n != 0 {
		t.Errorf("tenant B sees %d properties (%v)", n, err)
	}
	leaseSQL := `INSERT INTO property_leases (id, tenant_id, unit_id, start_on, rent_cents, deposit_cents, currency, due_day, status, synthetic)
		VALUES ($1, $2, $3, '2026-09-15', 150000, 150000, 'USD', 1, 'active', true)`
	mustOK("lease", leaseSQL, lease, a, unit)
	mustFail("second active lease on the unit", a, leaseSQL, uuid(t), a, unit)
	mustOK("lease resident", `INSERT INTO property_lease_residents (tenant_id, lease_id, resident_id, position) VALUES ($1, $2, $3, 0)`, a, lease, res)
	chargeSQL := `INSERT INTO property_charges (id, tenant_id, lease_id, kind, period, amount_cents, currency, due_on, synthetic)
		VALUES ($1, $2, $3, 'rent', '2026-12', 150000, 'USD', '2026-12-01', true)`
	mustOK("rent", chargeSQL, uuid(t), a, lease)
	mustFail("second rent for the month", a, chargeSQL, uuid(t), a, lease)
	mustFail("rent without a period", a, `INSERT INTO property_charges (id, tenant_id, lease_id, kind, amount_cents, currency, due_on, synthetic)
		VALUES ($1, $2, $3, 'rent', 150000, 'USD', '2026-12-01', true)`, uuid(t), a, lease)
	mustFail("bad period", a, `INSERT INTO property_charges (id, tenant_id, lease_id, kind, period, amount_cents, currency, due_on, synthetic)
		VALUES ($1, $2, $3, 'late_fee', '2026-13', 5000, 'USD', '2026-12-01', true)`, uuid(t), a, lease)
	mustFail("cash with processor ref", a, `INSERT INTO property_payments (id, tenant_id, lease_id, amount_cents, currency, method, status, processor_ref, idempotency_key, synthetic)
		VALUES ($1, $2, $3, 100, 'USD', 'cash', 'succeeded', 'SYNTH-ref', 'k', true)`, uuid(t), a, lease)
	mustFail("scheduled request without a time", a, `INSERT INTO property_requests (id, tenant_id, unit_id, category, priority, summary, status, synthetic)
		VALUES ($1, $2, $3, 'plumbing', 'urgent', 'SYNTH leak', 'scheduled', true)`, uuid(t), a, unit)
	mustOK("request", `INSERT INTO property_requests (id, tenant_id, unit_id, resident_id, category, priority, summary, status, synthetic)
		VALUES ($1, $2, $3, $4, 'plumbing', 'urgent', 'SYNTH leak', 'open', true)`, uuid(t), a, unit, res)
	mustOK("document", `INSERT INTO property_documents (id, tenant_id, owner_type, owner_id, title, kind, content_type, size_bytes, sha256, content_enc, synthetic)
		VALUES ($1, $2, 'lease', $3, 'SYNTH lease', 'lease', 'application/pdf', 3, repeat('ab', 32), '\x00'::bytea, true)`, uuid(t), a, lease)
	// Request flow v2.
	vendor, vendorB := uuid(t), uuid(t)
	mustOK("vendor", `INSERT INTO property_vendors (id, tenant_id, name, trade, synthetic) VALUES ($1, $2, 'SYNTH Pipes Co', 'plumbing', true)`, vendor, a)
	if err := exec(ctx, app, b, `INSERT INTO property_vendors (id, tenant_id, name, trade, synthetic) VALUES ($1, $2, 'SYNTH B Co', 'other', true)`, vendorB, b); err != nil {
		t.Fatalf("vendor b: %v", err)
	}
	mustOK("pending request", `INSERT INTO property_requests (id, tenant_id, unit_id, category, priority, summary, status, synthetic)
		VALUES ($1, $2, $3, 'plumbing', 'normal', 'SYNTH drip', 'pending', true)`, uuid(t), a, unit)
	mustFail("pending with a vendor", a, `INSERT INTO property_requests (id, tenant_id, unit_id, category, priority, summary, status, assignee_vendor_id, synthetic)
		VALUES ($1, $2, $3, 'plumbing', 'normal', 'SYNTH drip', 'pending', $4, true)`, uuid(t), a, unit, vendor)
	mustFail("pending emergency", a, `INSERT INTO property_requests (id, tenant_id, unit_id, category, priority, summary, status, emergency, synthetic)
		VALUES ($1, $2, $3, 'plumbing', 'urgent', 'SYNTH flood', 'pending', true, true)`, uuid(t), a, unit)
	mustOK("open with a vendor", `INSERT INTO property_requests (id, tenant_id, unit_id, category, priority, summary, status, assignee_vendor_id, synthetic)
		VALUES ($1, $2, $3, 'plumbing', 'normal', 'SYNTH drip', 'open', $4, true)`, uuid(t), a, unit, vendor)
	mustFail("another tenant's vendor", a, `INSERT INTO property_requests (id, tenant_id, unit_id, category, priority, summary, status, assignee_vendor_id, synthetic)
		VALUES ($1, $2, $3, 'plumbing', 'normal', 'SYNTH drip', 'open', $4, true)`, uuid(t), a, unit, vendorB)
	mustFail("declined without a reason", a, `INSERT INTO property_requests (id, tenant_id, unit_id, category, priority, summary, status, closed_at, synthetic)
		VALUES ($1, $2, $3, 'plumbing', 'low', 'SYNTH drip', 'declined', now(), true)`, uuid(t), a, unit)
	mustOK("declined with a reason", `INSERT INTO property_requests (id, tenant_id, unit_id, category, priority, summary, status, closed_at, decline_reason, synthetic)
		VALUES ($1, $2, $3, 'plumbing', 'low', 'SYNTH drip', 'declined', now(), 'SYNTH resident responsibility', true)`, uuid(t), a, unit)
	mustFail("declined not closed", a, `INSERT INTO property_requests (id, tenant_id, unit_id, category, priority, summary, status, decline_reason, synthetic)
		VALUES ($1, $2, $3, 'plumbing', 'low', 'SYNTH drip', 'declined', 'SYNTH no', true)`, uuid(t), a, unit)
	// newmill_app may not delete, nor change the append-only tables.
	mustFail("delete property", a, `DELETE FROM properties WHERE id = $1`, prop)
	mustFail("update lease residents", a, `UPDATE property_lease_residents SET position = 1`)
	mustFail("update a document's kind", a, `UPDATE property_documents SET kind = 'other'`)
	mustFail("update a document's owner", a, `UPDATE property_documents SET owner_id = $1`, prop)
	// Move-out deposit statement.
	item := uuid(t)
	mustOK("deposit item", `INSERT INTO property_deposit_items (id, tenant_id, lease_id, description, amount_cents, currency, synthetic)
		VALUES ($1, $2, $3, 'SYNTH carpet cleaning', 12500, 'USD', true)`, item, a, lease)
	mustFail("free deposit item", a, `INSERT INTO property_deposit_items (id, tenant_id, lease_id, description, amount_cents, currency, synthetic)
		VALUES ($1, $2, $3, 'SYNTH nothing', 0, 'USD', true)`, uuid(t), a, lease)
	mustOK("void a deposit item", `UPDATE property_deposit_items SET voided = true WHERE id = $1`, item)
	mustFail("reword a deposit item", a, `UPDATE property_deposit_items SET description = 'SYNTH other'`)
	settleSQL := `INSERT INTO property_deposit_settlements (id, tenant_id, lease_id, settled_on, held_cents, deductions_cents, currency, charge_id, synthetic)
		VALUES ($1, $2, $3, '2026-12-31', 150000, 12500, 'USD', $4, true)`
	mustFail("settlement without its adjustment", a, `INSERT INTO property_deposit_settlements (id, tenant_id, lease_id, settled_on, held_cents, deductions_cents, currency, synthetic)
		VALUES ($1, $2, $3, '2026-12-31', 150000, 12500, 'USD', true)`, uuid(t), a, lease)
	mustOK("settlement", settleSQL, uuid(t), a, lease, uuid(t))
	mustFail("second settlement", a, settleSQL, uuid(t), a, lease, uuid(t))
	mustFail("change a settlement", a, `UPDATE property_deposit_settlements SET held_cents = 0`)
	// Documents over the upload path: no inline bytes, PDF or image, up to
	// 50 MiB; the finished upload's id is the one change.
	upDoc := uuid(t)
	upSQL := `INSERT INTO property_documents (id, tenant_id, owner_type, owner_id, title, kind, content_type, size_bytes, sha256, by_upload, synthetic)
		VALUES ($1, $2, 'lease', $3, 'SYNTH signed lease', 'lease', $4, $5, repeat('ab', 32), true, true)`
	mustOK("uploaded document", upSQL, upDoc, a, lease, "application/pdf", 52428800)
	mustFail("uploaded document too large", a, upSQL, uuid(t), a, lease, "application/pdf", 52428801)
	mustFail("uploaded text document", a, upSQL, uuid(t), a, lease, "text/plain", 3)
	mustFail("inline document too large", a, `INSERT INTO property_documents (id, tenant_id, owner_type, owner_id, title, kind, content_type, size_bytes, sha256, content_enc, synthetic)
		VALUES ($1, $2, 'lease', $3, 'SYNTH lease', 'lease', 'application/pdf', 5242881, repeat('ab', 32), '\x00'::bytea, true)`, uuid(t), a, lease)
	mustFail("uploaded document with inline bytes", a, `INSERT INTO property_documents (id, tenant_id, owner_type, owner_id, title, kind, content_type, size_bytes, sha256, content_enc, by_upload, synthetic)
		VALUES ($1, $2, 'lease', $3, 'SYNTH lease', 'lease', 'application/pdf', 3, repeat('ab', 32), '\x00'::bytea, true, true)`, uuid(t), a, lease)
	mustFail("inline document with an upload", a, `UPDATE property_documents SET upload_id = $1 WHERE NOT by_upload`, uuid(t))
	mustOK("attach the upload", `UPDATE property_documents SET upload_id = $1 WHERE id = $2`, uuid(t), upDoc)
}

func TestPropertyMigrationsDownAndUp(t *testing.T) {
	ctx := context.Background()
	owner, _, down, _, _ := setup(ctx, t)
	if err := down(); err != nil {
		t.Fatalf("down: %v", err)
	}
	var n int
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND (tablename = 'properties' OR tablename LIKE 'property\_%')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d property tables left after down (%v)", n, err)
	}
	merged, err := migrate.Merge(coremigrations.FS, FS)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate.Up(ctx, owner, merged); err != nil {
		t.Fatalf("up again: %v", err)
	}
}
