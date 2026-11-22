package paypg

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
	"newmill-platform/internal/modules/payments"
	paymigrations "newmill-platform/internal/modules/payments/migrations"
	"newmill-platform/internal/modules/payments/paysvc"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

var synthAt = time.Date(2026, 11, 20, 16, 0, 0, 0, time.UTC)

type env struct {
	store            *Store
	tenantA, tenantB string
	userA            string
}

func uuid(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// setup migrates up as newmill_owner, adds two synthetic tenants and one
// synthetic user, and returns a Store whose pool acts as newmill_app.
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
	fsys, err := migrate.Merge(coremigrations.FS, paymigrations.FS)
	if err != nil {
		t.Fatalf("merge migrations: %v", err)
	}
	if err := migrate.Up(ctx, owner, fsys); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	e := env{tenantA: uuid(t), tenantB: uuid(t), userA: uuid(t)}
	for _, row := range [][2]string{{e.tenantA, "SYNTH-paypg-a"}, {e.tenantB, "SYNTH-paypg-b"}} {
		if _, err := owner.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1::uuid, $2, '{}'::jsonb, true)`, row[0], row[1]); err != nil {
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
	if e.store, err = New(app); err != nil {
		t.Fatal(err)
	}
	return e
}

func charge(t *testing.T, tenantID, client, appt string, kind payments.ChargeKind, cents int64) payments.Charge {
	return payments.Charge{ID: uuid(t), TenantID: tenantID, CustomerRef: client, BookingRef: appt, Kind: kind,
		Amount: payments.Dollars(cents), Synthetic: true, CreatedAt: synthAt}
}

func payment(t *testing.T, tenantID, client string, method payments.Method, status payments.PaymentStatus, cents int64) payments.Payment {
	return payments.Payment{ID: uuid(t), TenantID: tenantID, CustomerRef: client, Amount: payments.Dollars(cents),
		Method: method, Status: status, IdempotencyKey: uuid(t), Refunded: payments.Dollars(0), Synthetic: true,
		CreatedAt: synthAt, UpdatedAt: synthAt}
}

func TestChargesLive(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	s := e.store
	client, appt := uuid(t), uuid(t)
	c := charge(t, e.tenantA, client, appt, payments.BookingFee, 16000)
	if err := s.InsertCharge(ctx, c, ""); err != nil {
		t.Fatalf("InsertCharge: %v", err)
	}
	got, err := s.GetCharge(ctx, e.tenantA, c.ID)
	if err != nil || got != c {
		t.Fatalf("GetCharge = %+v, %v; want %+v", got, err, c)
	}
	if err := s.InsertCharge(ctx, charge(t, e.tenantA, client, appt, payments.BookingFee, 16000), ""); !errors.Is(err, paysvc.ErrDuplicate) {
		t.Errorf("second session fee err = %v, want duplicate", err)
	}
	if err := s.InsertCharge(ctx, c, ""); !errors.Is(err, paysvc.ErrDuplicate) {
		t.Errorf("same id err = %v, want duplicate", err)
	}
	if _, err := s.GetCharge(ctx, e.tenantB, c.ID); !errors.Is(err, paysvc.ErrNotFound) {
		t.Errorf("other tenant GetCharge err = %v, want not found", err)
	}
	if err := s.VoidCharge(ctx, e.tenantB, c.ID, "", synthAt); !errors.Is(err, paysvc.ErrNotFound) {
		t.Errorf("other tenant void err = %v, want not found", err)
	}
	if err := s.VoidCharge(ctx, e.tenantA, c.ID, e.userA, synthAt.Add(time.Hour)); err != nil {
		t.Fatalf("VoidCharge: %v", err)
	}
	if err := s.VoidCharge(ctx, e.tenantA, c.ID, e.userA, synthAt); !errors.Is(err, paysvc.ErrAlreadyVoided) {
		t.Errorf("second void err = %v", err)
	}
	got, _ = s.GetCharge(ctx, e.tenantA, c.ID)
	if !got.Voided || got.VoidedAt == nil || !got.VoidedAt.Equal(synthAt.Add(time.Hour)) {
		t.Errorf("voided charge read back as %+v", got)
	}
	if err := s.InsertCharge(ctx, charge(t, e.tenantA, client, appt, payments.BookingFee, 15000), e.userA); err != nil {
		t.Errorf("new fee after void: %v", err)
	}
	adj := charge(t, e.tenantA, client, "", payments.Adjustment, -500)
	if err := s.InsertCharge(ctx, adj, e.userA); err != nil {
		t.Errorf("adjustment: %v", err)
	}
	bad := charge(t, e.tenantA, client, "", payments.BookingFee, 100)
	bad.ID = "SYNTH-not-a-uuid"
	if err := s.InsertCharge(ctx, bad, ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad id err = %v", err)
	}
	cs, ps, err := s.ListForCustomer(ctx, e.tenantA, client)
	if err != nil || len(cs) != 3 || len(ps) != 0 {
		t.Errorf("ListForCustomer = %d charges, %d payments, %v", len(cs), len(ps), err)
	}
	if cs, _, _ := s.ListForCustomer(ctx, e.tenantB, client); len(cs) != 0 {
		t.Error("other tenant listed this tenant's charges")
	}
}

func TestPaymentsAndRefundsLive(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	s := e.store
	client := uuid(t)
	p := payment(t, e.tenantA, client, payments.Card, payments.Pending, 10000)
	if err := s.InsertPayment(ctx, p, "fake", e.userA); err != nil {
		t.Fatalf("InsertPayment: %v", err)
	}
	dup := payment(t, e.tenantA, client, payments.Cash, payments.Succeeded, 100)
	dup.IdempotencyKey = p.IdempotencyKey
	if err := s.InsertPayment(ctx, dup, "", ""); !errors.Is(err, paysvc.ErrDuplicate) {
		t.Errorf("reused key err = %v", err)
	}
	if _, err := s.AddRefund(ctx, paysvc.Refund{ID: uuid(t), TenantID: e.tenantA, PaymentID: p.ID, Amount: payments.Dollars(1), IdempotencyKey: uuid(t), At: synthAt}); !errors.Is(err, paysvc.ErrNotRefundable) {
		t.Errorf("refund of pending err = %v", err)
	}
	if _, err := s.FinishPayment(ctx, e.tenantA, p.ID, payments.Refunded, "", "", synthAt); !errors.Is(err, paysvc.ErrNotPending) {
		t.Errorf("finish to refunded err = %v", err)
	}
	if _, err := s.FinishPayment(ctx, e.tenantB, p.ID, payments.Succeeded, "SYNTH-fake-ch-1", "", synthAt); !errors.Is(err, paysvc.ErrNotFound) {
		t.Errorf("other tenant finish err = %v", err)
	}
	done, err := s.FinishPayment(ctx, e.tenantA, p.ID, payments.Succeeded, "SYNTH-fake-ch-1", "", synthAt.Add(time.Minute))
	if err != nil || done.Status != payments.Succeeded || done.ProcessorRef != "SYNTH-fake-ch-1" || !done.UpdatedAt.Equal(synthAt.Add(time.Minute)) {
		t.Fatalf("FinishPayment = %+v, %v", done, err)
	}
	if _, err := s.FinishPayment(ctx, e.tenantA, p.ID, payments.Failed, "", "SYNTH", synthAt); !errors.Is(err, paysvc.ErrNotPending) {
		t.Errorf("second finish err = %v", err)
	}
	refund := func(cents int64, key string) (payments.Payment, error) {
		return s.AddRefund(ctx, paysvc.Refund{ID: uuid(t), TenantID: e.tenantA, PaymentID: p.ID, Amount: payments.Dollars(cents),
			RefundRef: "SYNTH-fake-re", IdempotencyKey: key, By: e.userA, Synthetic: true, At: synthAt.Add(time.Hour)})
	}
	key := uuid(t)
	got, err := refund(4000, key)
	if err != nil || got.Status != payments.PartlyRefunded || got.Refunded != payments.Dollars(4000) {
		t.Fatalf("partial refund = %+v, %v", got, err)
	}
	if _, err := refund(1, key); !errors.Is(err, paysvc.ErrDuplicate) {
		t.Errorf("reused refund key err = %v", err)
	}
	if _, err := refund(6001, uuid(t)); !errors.Is(err, paysvc.ErrRefundTooLarge) {
		t.Errorf("over-refund err = %v", err)
	}
	got, err = refund(6000, uuid(t))
	if err != nil || got.Status != payments.Refunded || got.Refunded != payments.Dollars(10000) {
		t.Fatalf("final refund = %+v, %v", got, err)
	}
	read, err := s.GetPayment(ctx, e.tenantA, p.ID)
	if err != nil || read != got {
		t.Errorf("GetPayment = %+v, %v; want %+v", read, err, got)
	}
	if _, err := s.GetPayment(ctx, e.tenantB, p.ID); !errors.Is(err, paysvc.ErrNotFound) {
		t.Errorf("other tenant GetPayment err = %v", err)
	}
	cash := payment(t, e.tenantA, client, payments.Cash, payments.Succeeded, 2500)
	if err := s.InsertPayment(ctx, cash, "", ""); err != nil {
		t.Fatalf("cash InsertPayment: %v", err)
	}
	_, ps, err := s.ListForCustomer(ctx, e.tenantA, client)
	if err != nil || len(ps) != 2 {
		t.Errorf("ListForCustomer payments = %d, %v", len(ps), err)
	}
}

// TestServiceOverPostgres runs the whole service, with the fake processor,
// against the database store.
func TestServiceOverPostgres(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	runServiceScenario(ctx, t, e)
}
