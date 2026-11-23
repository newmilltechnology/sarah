package invpg

import (
	"context"
	"errors"
	"os"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	inv "newmill-platform/internal/modules/invoicing"
	"newmill-platform/internal/modules/invoicing/invsvc"
	invmigrations "newmill-platform/internal/modules/invoicing/migrations"
	"newmill-platform/internal/modules/payments"
	paymigrations "newmill-platform/internal/modules/payments/migrations"
	"newmill-platform/internal/modules/payments/paypg"
	"newmill-platform/internal/modules/payments/paysvc"
	"newmill-platform/internal/modules/payments/processor/fakeproc"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

var synthAt = time.Date(2026, 11, 23, 1, 30, 0, 0, time.UTC)

type env struct {
	owner            *pgxpool.Pool
	app              *pgxpool.Pool
	store            *Store
	svc              *invsvc.Service
	pay              *paysvc.Service
	tenantA, tenantB string
	admin, desk      authz.Actor
	adminB           authz.Actor
}

func uuid(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

type policies struct{}

func (policies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}}, nil
}

type payConfig struct{}

func (payConfig) Config(ctx context.Context, tenantID string) (payments.Config, error) {
	c := payments.DefaultConfig()
	c.Enabled = true
	return c, nil
}

type noPrices struct{}

func (noPrices) BookingPrice(ctx context.Context, tenantID, typeID string) (payments.Money, bool, error) {
	return payments.Money{}, false, nil
}

type files struct{ n int }

func (f *files) PutPDF(ctx context.Context, a authz.Actor, ownerType, ownerID, title string, body []byte) (string, error) {
	f.n++
	return ids.NewUUID()
}

func setup(ctx context.Context, t *testing.T) *env {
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
	fsys, err := migrate.Merge(coremigrations.FS, paymigrations.FS, invmigrations.FS)
	if err != nil {
		t.Fatalf("merge migrations: %v", err)
	}
	if err := migrate.Up(ctx, owner, fsys); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	e := &env{owner: owner, tenantA: uuid(t), tenantB: uuid(t)}
	for _, row := range [][2]string{{e.tenantA, "SYNTH-invpg-a"}, {e.tenantB, "SYNTH-invpg-b"}} {
		if _, err := owner.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1::uuid, $2, '{}'::jsonb, true)`, row[0], row[1]); err != nil {
			t.Fatalf("insert synthetic tenant: %v", err)
		}
	}
	user := func(tenant, role string) authz.Actor {
		id := uuid(t)
		if err := tenancy.WithTenant(ctx, owner, tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, synthetic)
				VALUES ($1::uuid, $2::uuid, $3, 'SYNTH user', $4, 'SYNTH-unusable-hash', true)`, id, tenant, "synth-"+id[:8]+"@example.invalid", role)
			return err
		}); err != nil {
			t.Fatalf("insert synthetic user: %v", err)
		}
		return authz.Actor{TenantID: tenant, UserID: id, Role: authz.Role(role), MFAVerified: true}
	}
	e.admin, e.desk, e.adminB = user(e.tenantA, "admin"), user(e.tenantA, "front_desk"), user(e.tenantB, "admin")
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("NEWMILL_TEST_DB_DSN could not be parsed as a connection string")
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, `SET ROLE newmill_app`)
		return err
	}
	if e.app, err = pgxpool.NewWithConfig(ctx, cfg); err != nil {
		t.Fatalf("app pool: %v", err)
	}
	t.Cleanup(e.app.Close)
	if e.store, err = New(e.app); err != nil {
		t.Fatal(err)
	}
	w := audit.NewWriter(audit.NewMemoryStore())
	payStore, err := paypg.New(e.app)
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return synthAt }
	if e.pay, err = paysvc.NewService(payStore, policies{}, w, fakeproc.New(), payConfig{}, noPrices{}, clock); err != nil {
		t.Fatal(err)
	}
	reg := settings.NewRegistry()
	if err := reg.Register(inv.Settings()...); err != nil {
		t.Fatal(err)
	}
	if e.svc, err = invsvc.New(invsvc.Deps{Store: e.store, Policies: policies{}, Writer: w, Charges: e.pay, Files: &files{},
		Config: &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}, Clock: clock}); err != nil {
		t.Fatal(err)
	}
	return e
}

func draft(customer string) inv.Draft {
	return inv.Draft{CustomerRef: customer, Title: "SYNTH work", Notes: "SYNTH note", Lines: []inv.Line{
		{Description: "SYNTH consult", QuantityMilli: 1000, UnitPrice: payments.Dollars(16000)},
		{Description: "SYNTH extra", QuantityMilli: 1500, UnitPrice: payments.Dollars(2000)},
	}}
}

func TestQuoteToInvoiceLive(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	customer := uuid(t)
	q, err := e.svc.CreateQuote(ctx, e.desk, draft(customer))
	if err != nil {
		t.Fatal(err)
	}
	d := draft(customer)
	d.Lines = d.Lines[1:]
	d.SourceType, d.SourceRef = "estimates.gfe", uuid(t)
	if q, err = e.svc.UpdateQuote(ctx, e.desk, q.ID, d); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.GetQuote(ctx, e.desk, q.ID)
	if err != nil || len(got.Lines) != 1 || got.Lines[0].Amount != payments.Dollars(3000) || got.Total != payments.Dollars(3000) ||
		got.SourceRef != d.SourceRef || got.CreatedAt != q.CreatedAt.Truncate(time.Microsecond) {
		t.Fatalf("read back: %v %+v", err, got)
	}
	if q, err = e.svc.SendQuote(ctx, e.desk, q.ID); err != nil || q.Number != "Q-000001" || q.ExpiresOn != time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC) {
		t.Fatalf("send: %v %+v", err, q)
	}
	if q, err = e.svc.AcceptQuote(ctx, e.desk, q.ID); err != nil || q.Status != inv.QuoteAccepted || q.AcceptedAt == nil {
		t.Fatalf("accept: %v", err)
	}
	i, created, err := e.svc.ConvertQuote(ctx, e.desk, q.ID)
	if err != nil || !created || i.QuoteID != q.ID || len(i.Lines) != 1 {
		t.Fatalf("convert: %v %v %+v", err, created, i)
	}
	again, created, err := e.svc.ConvertQuote(ctx, e.desk, q.ID)
	if err != nil || created || again.ID != i.ID {
		t.Fatalf("second convert: %v %v", err, created)
	}
	if i, err = e.svc.IssueInvoice(ctx, e.desk, i.ID); err != nil || i.Status != inv.InvoiceIssued || i.Number != "INV-000001" || i.PDFDocumentID == "" {
		t.Fatalf("issue: %v %+v", err, i)
	}
	l, err := e.pay.Ledger(ctx, e.admin, customer)
	if err != nil || len(l.Charges) != 1 || l.Charges[0].ID != i.ChargeID || l.Charges[0].Kind != inv.ChargeKind ||
		!l.Charges[0].DueOn.Equal(i.DueOn) || l.Balance != i.Total {
		t.Fatalf("ledger: %v %+v", err, l)
	}
	if v, err := e.svc.VoidInvoice(ctx, e.admin, i.ID, "SYNTH duplicate"); err != nil || v.Status != inv.InvoiceVoid || v.VoidedAt == nil {
		t.Fatalf("void: %v", err)
	}
	if l, _ = e.pay.Ledger(ctx, e.admin, customer); l.Balance != payments.Dollars(0) {
		t.Fatalf("balance after void = %v", l.Balance)
	}
	// Lists, filters and the cursor.
	for n := 0; n < 3; n++ {
		if _, err := e.svc.CreateInvoice(ctx, e.desk, draft(customer)); err != nil {
			t.Fatal(err)
		}
	}
	// The clock is fixed, so all four invoices share created_at and the
	// order falls to id. Check the order and that two pages cover all four
	// once each, not which invoice comes first.
	page, err := e.svc.ListInvoices(ctx, e.desk, invsvc.Filter{CustomerRef: customer, Limit: 2})
	if err != nil || len(page) != 2 {
		t.Fatalf("page 1: %v %d", err, len(page))
	}
	rest, err := e.svc.ListInvoices(ctx, e.desk, invsvc.Filter{CustomerRef: customer, Limit: 10, Cursor: page[1].ID})
	if err != nil || len(rest) != 2 {
		t.Fatalf("page 2: %v %d", err, len(rest))
	}
	all := append(append([]inv.Invoice(nil), page...), rest...)
	seen := map[string]bool{}
	for n, got := range all {
		if n > 0 {
			prev := all[n-1]
			if got.CreatedAt.After(prev.CreatedAt) || (got.CreatedAt.Equal(prev.CreatedAt) && got.ID >= prev.ID) {
				t.Fatalf("order at %d: %s %v after %s %v", n, got.ID, got.CreatedAt, prev.ID, prev.CreatedAt)
			}
		}
		if seen[got.ID] {
			t.Fatalf("invoice %s listed twice", got.ID)
		}
		seen[got.ID] = true
		one, err := e.svc.GetInvoice(ctx, e.desk, got.ID)
		if err != nil || len(one.Lines) != len(got.Lines) || one.Total != got.Total {
			t.Fatalf("listed invoice %s differs from its read: %v", got.ID, err)
		}
	}
	if !seen[i.ID] {
		t.Fatal("the converted invoice is missing from the pages")
	}
	if vs, _ := e.svc.ListInvoices(ctx, e.desk, invsvc.Filter{Status: inv.InvoiceVoid}); len(vs) != 1 {
		t.Fatalf("void filter: %d", len(vs))
	}
	if qs, _ := e.svc.ListQuotes(ctx, e.desk, invsvc.Filter{}); len(qs) != 1 || qs[0].InvoiceID != i.ID {
		t.Fatal("quote list")
	}
	// Another tenant sees none of it.
	if _, err := e.svc.GetInvoice(ctx, e.adminB, i.ID); err == nil {
		t.Fatal("tenant B read tenant A's invoice")
	}
	if list, _ := e.svc.ListInvoices(ctx, e.adminB, invsvc.Filter{}); len(list) != 0 {
		t.Fatal("tenant B listed tenant A's invoices")
	}
}

func TestNumbersGaplessUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	customer := uuid(t)
	var made []string
	for n := 0; n < 12; n++ {
		i, err := e.svc.CreateInvoice(ctx, e.desk, draft(customer))
		if err != nil {
			t.Fatal(err)
		}
		made = append(made, i.ID)
	}
	var mu sync.Mutex
	var numbers []string
	var wg sync.WaitGroup
	for _, id := range made {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			i, err := e.svc.IssueInvoice(ctx, e.desk, id)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Errorf("issue: %v", err)
				return
			}
			numbers = append(numbers, i.Number)
		}(id)
	}
	wg.Wait()
	sort.Strings(numbers)
	for n, got := range numbers {
		if want := inv.FormatNumber("INV-", int64(n+1)); got != want {
			t.Fatalf("numbers = %v", numbers)
		}
	}
	// Tenant B counts from 1 on its own.
	b, _ := e.svc.CreateInvoice(ctx, e.adminB, draft(customer))
	if b, err := e.svc.IssueInvoice(ctx, e.adminB, b.ID); err != nil || b.Number != "INV-000001" {
		t.Fatalf("tenant B number: %v %s", err, b.Number)
	}
}

func TestStoreStatesLive(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	customer := uuid(t)
	i, _ := e.svc.CreateInvoice(ctx, e.desk, draft(customer))
	charge := uuid(t)
	day := time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC)
	began, err := e.store.BeginIssue(ctx, e.tenantA, i.ID, "INV-", day, day.AddDate(0, 0, 30), charge)
	if err != nil || began.Status != inv.InvoiceIssuing || began.ChargeID != charge {
		t.Fatalf("begin: %v %+v", err, began)
	}
	// A second begin keeps the first number and charge id.
	again, err := e.store.BeginIssue(ctx, e.tenantA, i.ID, "INV-", day, day, uuid(t))
	if err != nil || again.Number != began.Number || again.ChargeID != charge {
		t.Fatalf("second begin: %v %+v", err, again)
	}
	if err := e.store.SetPDF(ctx, e.tenantA, i.ID, uuid(t)); !errors.Is(err, invsvc.ErrState) {
		t.Fatalf("pdf while issuing: %v", err)
	}
	if err := e.store.UpdateInvoiceDraft(ctx, i); !errors.Is(err, invsvc.ErrState) {
		t.Fatalf("update issuing: %v", err)
	}
	if _, err := e.store.VoidInvoice(ctx, e.tenantA, i.ID, e.admin.UserID, "SYNTH", synthAt); !errors.Is(err, invsvc.ErrState) {
		t.Fatalf("void issuing: %v", err)
	}
	if _, err := e.store.FinishIssue(ctx, e.tenantA, i.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.GetInvoice(ctx, e.tenantB, i.ID); !errors.Is(err, invsvc.ErrMissing) {
		t.Fatalf("cross-tenant get: %v", err)
	}
	if _, err := e.store.GetInvoice(ctx, e.tenantA, uuid(t)); !errors.Is(err, invsvc.ErrMissing) {
		t.Fatalf("missing: %v", err)
	}
}

// The database itself refuses what the service never asks: changing an
// issued invoice, its lines, moving its status back, or deleting it.
func TestGuardsLive(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	i, _ := e.svc.CreateInvoice(ctx, e.desk, draft(uuid(t)))
	i, err := e.svc.IssueInvoice(ctx, e.desk, i.ID)
	if err != nil {
		t.Fatal(err)
	}
	refused := func(name, sql string, args ...any) {
		t.Helper()
		err := tenancy.WithTenant(ctx, e.app, e.tenantA, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, sql, args...)
			return err
		})
		if err == nil {
			t.Errorf("%s: allowed", name)
		}
	}
	refused("edit title", `UPDATE invoices SET title = 'SYNTH changed' WHERE id = $1::uuid`, i.ID)
	refused("edit total", `UPDATE invoices SET total_cents = 1 WHERE id = $1::uuid`, i.ID)
	refused("edit number", `UPDATE invoices SET number = 'INV-999999' WHERE id = $1::uuid`, i.ID)
	refused("back to draft", `UPDATE invoices SET status = 'draft', number = NULL WHERE id = $1::uuid`, i.ID)
	refused("edit line", `DELETE FROM invoice_lines WHERE invoice_id = $1::uuid`, i.ID)
	refused("add line", `INSERT INTO invoice_lines (invoice_id, tenant_id, position, description, quantity_milli, unit_price_cents, amount_cents, synthetic)
		VALUES ($1::uuid, $2::uuid, 50, 'SYNTH', 1000, 1, 1, true)`, i.ID, e.tenantA)
	refused("delete invoice", `DELETE FROM invoices WHERE id = $1::uuid`, i.ID)
	refused("delete counter", `DELETE FROM invoicing_counters`)
	q, _ := e.svc.CreateQuote(ctx, e.desk, draft(uuid(t)))
	q, _ = e.svc.SendQuote(ctx, e.desk, q.ID)
	refused("edit sent quote", `UPDATE quotes SET notes = 'SYNTH' WHERE id = $1::uuid`, q.ID)
	refused("unsend quote", `UPDATE quotes SET status = 'draft', number = NULL WHERE id = $1::uuid`, q.ID)
	refused("convert unaccepted", `UPDATE quotes SET invoice_id = $2::uuid WHERE id = $1::uuid`, q.ID, i.ID)
	// Row level security: tenant B's transaction sees nothing of tenant A.
	var n int
	if err := tenancy.WithTenant(ctx, e.app, e.tenantB, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM invoices) + (SELECT count(*) FROM quotes) +
			(SELECT count(*) FROM invoice_lines) + (SELECT count(*) FROM invoicing_counters)`).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("tenant B sees %d rows: %v", n, err)
	}
}

func TestMigrationsDownAndUp(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	down, err := invmigrations.FS.ReadFile("16001_invoicing.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.owner.Exec(ctx, string(down)); err != nil {
		t.Fatalf("down: %v", err)
	}
	up, _ := invmigrations.FS.ReadFile("16001_invoicing.up.sql")
	if _, err := e.owner.Exec(ctx, string(up)); err != nil {
		t.Fatalf("up again: %v", err)
	}
}
