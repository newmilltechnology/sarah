package invsvc

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	inv "newmill-platform/internal/modules/invoicing"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/paysvc"
	"newmill-platform/internal/modules/payments/processor/fakeproc"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
)

const (
	synthTenant    = "5c5c5c5c-0000-4000-8000-000000000001"
	synthOther     = "5c5c5c5c-0000-4000-8000-000000000002"
	synthAdmin     = "5c5c5c5c-0000-4000-8000-0000000000a1"
	synthDesk      = "5c5c5c5c-0000-4000-8000-0000000000f1"
	synthClinician = "5c5c5c5c-0000-4000-8000-0000000000c1" // the core's role name; on the team for synthCustomer
	synthCustomer  = "5c5c5c5c-0000-4000-8000-0000000000d1"
	synthCustomer2 = "5c5c5c5c-0000-4000-8000-0000000000d2"
	synthAccount   = "5c5c5c5c-0000-4000-8000-0000000000d3"
	synthBooking   = "5c5c5c5c-0000-4000-8000-0000000000e1"
)

// 2026-11-23 01:30 UTC is 2026-11-22 at -10.
var synthNow = time.Date(2026, 11, 23, 1, 30, 0, 0, time.UTC)

var zone = time.FixedZone("SYNTH-10", -10*3600)

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

type team struct{}

func (team) OnCareTeam(tenantID, userID, customerRef string) bool {
	return tenantID == synthTenant && userID == synthClinician && customerRef == synthCustomer
}

type policies struct{}

func (policies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}, CareTeam: team{}}, nil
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

// flakyCharges fails PostCharge while fail is set, then passes to payments.
type flakyCharges struct {
	*paysvc.Service
	fail bool
}

func (f *flakyCharges) PostCharge(ctx context.Context, c payments.Charge) (payments.Charge, bool, error) {
	if f.fail {
		return payments.Charge{}, false, paysvc.ErrInternal
	}
	return f.Service.PostCharge(ctx, c)
}

type put struct {
	owner, ownerID, title string
	body                  []byte
}

type files struct {
	puts []put
	fail bool
}

func (f *files) PutPDF(ctx context.Context, a authz.Actor, ownerType, ownerID, title string, body []byte) (string, error) {
	if f.fail {
		return "", ErrInternal
	}
	f.puts = append(f.puts, put{ownerType, ownerID, title, body})
	return "5c5c5c5c-0000-4000-8000-00000000f00" + string(rune('0'+len(f.puts))), nil
}

type billTo struct{}

func (billTo) BillTo(ctx context.Context, tenantID, customerRef, accountRef string) ([]string, error) {
	return []string{"SYNTH Customer One"}, nil
}

type fixture struct {
	svc     *Service
	store   *MemoryStore
	pay     *paysvc.Service
	charges *flakyCharges
	files   *files
	log     *audit.MemoryStore
	set     *settings.Settings
	now     time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{store: NewMemoryStore(), files: &files{}, log: audit.NewMemoryStore(), now: synthNow}
	w := audit.NewWriter(f.log)
	var err error
	f.pay, err = paysvc.NewService(paysvc.NewMemoryStore(), policies{}, w, fakeproc.New(), payConfig{}, noPrices{}, func() time.Time { return f.now })
	if err != nil {
		t.Fatal(err)
	}
	f.charges = &flakyCharges{Service: f.pay}
	reg := settings.NewRegistry()
	if err := reg.Register(inv.Settings()...); err != nil {
		t.Fatal(err)
	}
	f.set = &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
	f.svc, err = New(Deps{Store: f.store, Policies: policies{}, Writer: w, Charges: f.charges, Files: f.files,
		BillTo: billTo{}, Config: f.set, Clock: func() time.Time { return f.now }, Zone: zone})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func actor(id string, role authz.Role) authz.Actor {
	return authz.Actor{TenantID: synthTenant, UserID: id, Role: role, MFAVerified: true}
}

var (
	admin     = actor(synthAdmin, authz.RoleAdmin)
	desk      = actor(synthDesk, authz.RoleFrontDesk)
	clinician = actor(synthClinician, authz.RoleClinician)
)

func draft(customer string) inv.Draft {
	return inv.Draft{CustomerRef: customer, Title: "SYNTH work", Notes: "SYNTH note", Lines: []inv.Line{
		{Description: "SYNTH consult", QuantityMilli: 1000, UnitPrice: payments.Dollars(16000)},
		{Description: "SYNTH extra", QuantityMilli: 1500, UnitPrice: payments.Dollars(2000)},
	}}
}

func code(err error) phiguard.Code {
	if err == nil {
		return ""
	}
	return phiguard.ClientOf(err).Code
}

func TestNewNeedsDeps(t *testing.T) {
	if _, err := New(Deps{}); err == nil {
		t.Fatal("empty deps taken")
	}
}

func TestQuoteLifecycleAndConvert(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	q, err := f.svc.CreateQuote(ctx, desk, draft(synthCustomer))
	if err != nil {
		t.Fatal(err)
	}
	if q.Status != inv.QuoteDraft || q.Number != "" || q.Total != payments.Dollars(19000) || !q.Synthetic {
		t.Fatalf("draft = %+v", q)
	}
	d := draft(synthCustomer)
	d.Lines = d.Lines[:1]
	if q, err = f.svc.UpdateQuote(ctx, desk, q.ID, d); err != nil || q.Total != payments.Dollars(16000) || len(q.Lines) != 1 {
		t.Fatalf("update: %v %+v", err, q)
	}
	if q, err = f.svc.SendQuote(ctx, desk, q.ID); err != nil {
		t.Fatal(err)
	}
	// Today at -10 is 22 November; 30 days on is 22 December.
	if q.Number != "Q-000001" || q.Status != inv.QuoteSent || q.SentOn != day(2026, 11, 22) || q.ExpiresOn != day(2026, 12, 22) {
		t.Fatalf("sent = %+v", q)
	}
	if _, err := f.svc.UpdateQuote(ctx, desk, q.ID, d); code(err) != phiguard.ErrInvalid {
		t.Fatalf("edit after send: %v", err)
	}
	if _, err := f.svc.SendQuote(ctx, desk, q.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("second send: %v", err)
	}
	if _, _, err := f.svc.ConvertQuote(ctx, desk, q.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("convert before accept: %v", err)
	}
	if q, err = f.svc.AcceptQuote(ctx, desk, q.ID); err != nil || q.Status != inv.QuoteAccepted || q.AcceptedBy != synthDesk {
		t.Fatalf("accept: %v %+v", err, q)
	}
	if _, err := f.svc.DeclineQuote(ctx, desk, q.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("decline after accept: %v", err)
	}
	i, created, err := f.svc.ConvertQuote(ctx, desk, q.ID)
	if err != nil || !created {
		t.Fatalf("convert: %v %v", err, created)
	}
	if i.Status != inv.InvoiceDraft || i.QuoteID != q.ID || i.Number != "" || i.Total != q.Total ||
		len(i.Lines) != 1 || i.Lines[0] != q.Lines[0] || i.CustomerRef != synthCustomer || i.Title != q.Title {
		t.Fatalf("invoice = %+v", i)
	}
	again, created, err := f.svc.ConvertQuote(ctx, desk, q.ID)
	if err != nil || created || again.ID != i.ID {
		t.Fatalf("second convert: %v %v %s", err, created, again.ID)
	}
	if q, _ = f.svc.GetQuote(ctx, desk, q.ID); q.InvoiceID != i.ID {
		t.Fatal("quote not linked")
	}
	q2, _ := f.svc.CreateQuote(ctx, desk, draft(synthCustomer))
	if q2, _ = f.svc.SendQuote(ctx, desk, q2.ID); q2.Number != "Q-000002" {
		t.Fatalf("second number %s", q2.Number)
	}
}

func TestQuoteRules(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	empty, _ := f.svc.CreateQuote(ctx, desk, inv.Draft{CustomerRef: synthCustomer})
	if _, err := f.svc.SendQuote(ctx, desk, empty.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("send with no lines: %v", err)
	}
	past := draft(synthCustomer)
	past.Date = day(2026, 11, 1)
	old, _ := f.svc.CreateQuote(ctx, desk, past)
	if _, err := f.svc.SendQuote(ctx, desk, old.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("send already expired: %v", err)
	}
	own := draft(synthCustomer)
	own.Date = day(2026, 11, 25)
	q, _ := f.svc.CreateQuote(ctx, desk, own)
	if q, _ = f.svc.SendQuote(ctx, desk, q.ID); q.ExpiresOn != day(2026, 11, 25) {
		t.Fatalf("own expiry replaced: %v", q.ExpiresOn)
	}
	// The 25th is the last open day; on the 26th (at -10) it has expired.
	f.now = time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
	if _, err := f.svc.AcceptQuote(ctx, desk, q.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("accept expired: %v", err)
	}
	if got, _ := f.svc.GetQuote(ctx, desk, q.ID); got.State(f.svc.Today()) != inv.QuoteExpired {
		t.Fatal("not read as expired")
	}
	q3, _ := f.svc.CreateQuote(ctx, desk, draft(synthCustomer))
	q3, _ = f.svc.SendQuote(ctx, desk, q3.ID)
	if q3, err := f.svc.DeclineQuote(ctx, desk, q3.ID); err != nil || q3.Status != inv.QuoteDeclined || q3.DeclinedBy != synthDesk {
		t.Fatalf("decline: %v", err)
	}
	if _, _, err := f.svc.ConvertQuote(ctx, desk, q3.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("convert declined: %v", err)
	}
	if _, err := f.svc.CreateQuote(ctx, desk, inv.Draft{}); code(err) != phiguard.ErrInvalid {
		t.Fatalf("no customer: %v", err)
	}
}

func ledger(t *testing.T, f *fixture, customer string) paysvc.Ledger {
	t.Helper()
	l, err := f.pay.Ledger(context.Background(), admin, customer)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestIssuePostsOneChargeAndPDF(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	i, err := f.svc.CreateInvoice(ctx, desk, draft(synthCustomer))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.UpdateInvoice(ctx, desk, i.ID, draft(synthCustomer)); err != nil {
		t.Fatal(err)
	}
	if i, err = f.svc.IssueInvoice(ctx, desk, i.ID); err != nil {
		t.Fatal(err)
	}
	if i.Status != inv.InvoiceIssued || i.Number != "INV-000001" || i.IssuedOn != day(2026, 11, 22) || i.DueOn != day(2026, 12, 22) {
		t.Fatalf("issued = %+v", i)
	}
	l := ledger(t, f, synthCustomer)
	if len(l.Charges) != 1 || l.Balance != payments.Dollars(19000) {
		t.Fatalf("ledger = %+v", l)
	}
	c := l.Charges[0]
	if c.ID != i.ChargeID || c.Kind != inv.ChargeKind || c.DueOn != i.DueOn || c.Amount != i.Total || c.BookingRef != "" {
		t.Fatalf("charge = %+v", c)
	}
	if len(f.files.puts) != 1 || i.PDFDocumentID == "" {
		t.Fatalf("pdf not stored: %d %q", len(f.files.puts), i.PDFDocumentID)
	}
	p := f.files.puts[0]
	if p.owner != inv.OwnerInvoice || p.ownerID != i.ID || p.title != "Invoice INV-000001" || !bytes.HasPrefix(p.body, []byte("%PDF-1.4")) {
		t.Fatalf("put = %s %s %s", p.owner, p.ownerID, p.title)
	}
	for _, s := range []string{"(SYNTH Customer One)", "(Number: INV-000001)", "($190.00)", "(1.5)"} {
		if !bytes.Contains(p.body, []byte(s)) {
			t.Errorf("pdf lacks %s", s)
		}
	}
	// Issue again: same invoice, no second charge, no second PDF.
	again, err := f.svc.IssueInvoice(ctx, desk, i.ID)
	if err != nil || again.Number != i.Number || len(ledger(t, f, synthCustomer).Charges) != 1 || len(f.files.puts) != 1 {
		t.Fatalf("second issue: %v", err)
	}
	if _, err := f.svc.UpdateInvoice(ctx, desk, i.ID, draft(synthCustomer)); code(err) != phiguard.ErrInvalid {
		t.Fatalf("edit issued: %v", err)
	}
	i2, _ := f.svc.CreateInvoice(ctx, desk, draft(synthCustomer))
	if i2, _ = f.svc.IssueInvoice(ctx, desk, i2.ID); i2.Number != "INV-000002" {
		t.Fatalf("gapless: %s", i2.Number)
	}
}

func TestIssueRetryAfterChargeFailure(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	i, _ := f.svc.CreateInvoice(ctx, desk, draft(synthCustomer))
	f.charges.fail = true
	if _, err := f.svc.IssueInvoice(ctx, desk, i.ID); code(err) != phiguard.ErrInternal {
		t.Fatalf("err = %v", err)
	}
	stuck, _ := f.svc.GetInvoice(ctx, desk, i.ID)
	if stuck.Status != inv.InvoiceIssuing || stuck.Number != "INV-000001" || stuck.ChargeID == "" {
		t.Fatalf("stuck = %+v", stuck)
	}
	if _, err := f.svc.UpdateInvoice(ctx, desk, i.ID, draft(synthCustomer)); code(err) != phiguard.ErrInvalid {
		t.Fatal("an issuing invoice was edited")
	}
	f.charges.fail = false
	done, err := f.svc.IssueInvoice(ctx, desk, i.ID)
	if err != nil || done.Status != inv.InvoiceIssued || done.Number != "INV-000001" || done.ChargeID != stuck.ChargeID {
		t.Fatalf("retry: %v %+v", err, done)
	}
	if l := ledger(t, f, synthCustomer); len(l.Charges) != 1 || l.Charges[0].ID != stuck.ChargeID {
		t.Fatalf("charges = %d", len(l.Charges))
	}
	// A crash after the charge but before issued: the repeat adds nothing.
	i2, _ := f.svc.CreateInvoice(ctx, desk, draft(synthCustomer))
	mid, _ := f.store.BeginIssue(ctx, synthTenant, i2.ID, "INV-", day(2026, 11, 22), day(2026, 12, 22), "5c5c5c5c-0000-4000-8000-0000000000c9")
	if _, _, err := f.pay.PostCharge(ctx, payments.Charge{ID: mid.ChargeID, TenantID: synthTenant, CustomerRef: synthCustomer,
		Kind: inv.ChargeKind, Amount: mid.Total, DueOn: mid.DueOn, Synthetic: true, CreatedAt: synthNow}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.IssueInvoice(ctx, desk, i2.ID); err != nil {
		t.Fatal(err)
	}
	if l := ledger(t, f, synthCustomer); len(l.Charges) != 2 {
		t.Fatalf("charges after crash retry = %d", len(l.Charges))
	}
}

func TestIssueRules(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	empty, _ := f.svc.CreateInvoice(ctx, desk, inv.Draft{CustomerRef: synthCustomer})
	if _, err := f.svc.IssueInvoice(ctx, desk, empty.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("no lines: %v", err)
	}
	zero := draft(synthCustomer)
	zero.Lines = []inv.Line{{Description: "SYNTH free", QuantityMilli: 1000, UnitPrice: payments.Dollars(0)}}
	z, _ := f.svc.CreateInvoice(ctx, desk, zero)
	if _, err := f.svc.IssueInvoice(ctx, desk, z.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("zero total: %v", err)
	}
	past := draft(synthCustomer)
	past.Date = day(2026, 11, 1)
	p, _ := f.svc.CreateInvoice(ctx, desk, past)
	if _, err := f.svc.IssueInvoice(ctx, desk, p.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("due in the past: %v", err)
	}
	own := draft(synthCustomer)
	own.Date = day(2026, 12, 1)
	o, _ := f.svc.CreateInvoice(ctx, desk, own)
	if o, _ = f.svc.IssueInvoice(ctx, desk, o.ID); o.DueOn != day(2026, 12, 1) {
		t.Fatalf("own due date replaced: %v", o.DueOn)
	}
	// Refused issues took no number: this one is the second.
	if o.Number != "INV-000001" {
		t.Fatalf("number = %s", o.Number)
	}
	// Two invoices for the same booking both post a charge.
	b := draft(synthCustomer)
	b.BookingRef = synthBooking
	for n := 0; n < 2; n++ {
		x, _ := f.svc.CreateInvoice(ctx, desk, b)
		if _, err := f.svc.IssueInvoice(ctx, desk, x.ID); err != nil {
			t.Fatal(err)
		}
	}
	if l := ledger(t, f, synthCustomer); len(l.Charges) != 3 {
		t.Fatalf("charges = %d, want 3", len(l.Charges))
	}
	// A bad prefix stored in settings is refused, not printed.
	if err := f.set.Store.Put(ctx, synthTenant, inv.KeyInvoicePrefix, "IN V", synthAdmin, synthNow); err != nil {
		t.Fatal(err)
	}
	x, _ := f.svc.CreateInvoice(ctx, desk, draft(synthCustomer))
	if _, err := f.svc.IssueInvoice(ctx, desk, x.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("bad prefix: %v", err)
	}
	if err := f.set.Store.Put(ctx, synthTenant, inv.KeyInvoicePrefix, "B-", synthAdmin, synthNow); err != nil {
		t.Fatal(err)
	}
	if x, _ = f.svc.IssueInvoice(ctx, desk, x.ID); x.Number != "B-000004" {
		t.Fatalf("prefix: %s", x.Number)
	}
}

func TestAccountInvoice(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	d := draft("")
	d.AccountRef = synthAccount
	i, err := f.svc.CreateInvoice(ctx, desk, d)
	if err != nil {
		t.Fatal(err)
	}
	if i, err = f.svc.IssueInvoice(ctx, desk, i.ID); err != nil {
		t.Fatal(err)
	}
	l, err := f.pay.AccountLedger(ctx, admin, synthAccount)
	if err != nil || len(l.Charges) != 1 || l.Charges[0].AccountRef != synthAccount || l.Balance != i.Total {
		t.Fatalf("account ledger: %v %+v", err, l)
	}
}

func TestPDFFailureAndRender(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.files.fail = true
	i, _ := f.svc.CreateInvoice(ctx, desk, draft(synthCustomer))
	i, err := f.svc.IssueInvoice(ctx, desk, i.ID)
	if err != nil || i.Status != inv.InvoiceIssued || i.PDFDocumentID != "" {
		t.Fatalf("issue with failing files: %v %+v", err, i)
	}
	if _, err := f.svc.RenderPDF(ctx, desk, i.ID); code(err) != phiguard.ErrInternal {
		t.Fatalf("render while failing: %v", err)
	}
	f.files.fail = false
	if i, err = f.svc.RenderPDF(ctx, desk, i.ID); err != nil || i.PDFDocumentID == "" {
		t.Fatalf("render: %v", err)
	}
	if got, _ := f.svc.GetInvoice(ctx, desk, i.ID); got.PDFDocumentID != i.PDFDocumentID {
		t.Fatal("pdf not recorded")
	}
	d, _ := f.svc.CreateInvoice(ctx, desk, draft(synthCustomer))
	if _, err := f.svc.RenderPDF(ctx, desk, d.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("render a draft: %v", err)
	}
	// With no files store at all, issue still succeeds.
	f.svc.d.Files = nil
	n, _ := f.svc.CreateInvoice(ctx, desk, draft(synthCustomer))
	if n, err = f.svc.IssueInvoice(ctx, desk, n.ID); err != nil || n.Status != inv.InvoiceIssued {
		t.Fatalf("issue without files: %v", err)
	}
}

func TestVoid(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	i, _ := f.svc.CreateInvoice(ctx, desk, draft(synthCustomer))
	if _, err := f.svc.VoidInvoice(ctx, admin, i.ID, "SYNTH reason"); code(err) != phiguard.ErrInvalid {
		t.Fatalf("void a draft: %v", err)
	}
	i, _ = f.svc.IssueInvoice(ctx, desk, i.ID)
	if _, err := f.svc.VoidInvoice(ctx, desk, i.ID, "SYNTH reason"); code(err) != phiguard.ErrForbidden {
		t.Fatalf("desk void: %v", err)
	}
	if _, err := f.svc.VoidInvoice(ctx, admin, i.ID, " "); code(err) != phiguard.ErrInvalid {
		t.Fatalf("no reason: %v", err)
	}
	v, err := f.svc.VoidInvoice(ctx, admin, i.ID, "SYNTH duplicate")
	if err != nil || v.Status != inv.InvoiceVoid || v.Number != i.Number || v.VoidedBy != synthAdmin || v.VoidReason != "SYNTH duplicate" {
		t.Fatalf("void: %v %+v", err, v)
	}
	l := ledger(t, f, synthCustomer)
	if !l.Charges[0].Voided || l.Balance != payments.Dollars(0) {
		t.Fatalf("charge not voided: %+v", l)
	}
	if _, err := f.svc.VoidInvoice(ctx, admin, i.ID, "SYNTH again"); code(err) != phiguard.ErrInvalid {
		t.Fatalf("second void: %v", err)
	}
	if _, err := f.svc.IssueInvoice(ctx, desk, i.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("issue a void invoice: %v", err)
	}
	// The charge already voided (a retry after a failure): void finishes.
	j, _ := f.svc.CreateInvoice(ctx, desk, draft(synthCustomer))
	j, _ = f.svc.IssueInvoice(ctx, desk, j.ID)
	if err := f.pay.VoidCharge(ctx, admin, j.ChargeID); err != nil {
		t.Fatal(err)
	}
	if j, err = f.svc.VoidInvoice(ctx, admin, j.ID, "SYNTH retry"); err != nil || j.Status != inv.InvoiceVoid {
		t.Fatalf("void retry: %v", err)
	}
}

func TestAccess(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	other, err := f.svc.CreateInvoice(ctx, desk, draft(synthCustomer2))
	if err != nil {
		t.Fatal(err)
	}
	mine, _ := f.svc.CreateInvoice(ctx, desk, draft(synthCustomer))
	// A clinician off the customer's team sees nothing of it.
	if _, err := f.svc.GetInvoice(ctx, clinician, other.ID); code(err) != phiguard.ErrNotFound {
		t.Fatalf("off-team read: %v", err)
	}
	if _, err := f.svc.GetInvoice(ctx, clinician, mine.ID); err != nil {
		t.Fatalf("on-team read: %v", err)
	}
	if _, err := f.svc.CreateInvoice(ctx, clinician, draft(synthCustomer2)); code(err) != phiguard.ErrForbidden {
		t.Fatalf("off-team create: %v", err)
	}
	// Moving a draft to a customer the actor may not write is refused.
	if _, err := f.svc.UpdateInvoice(ctx, clinician, mine.ID, draft(synthCustomer2)); code(err) != phiguard.ErrForbidden {
		t.Fatalf("move draft: %v", err)
	}
	list, err := f.svc.ListInvoices(ctx, clinician, Filter{})
	if err != nil || len(list) != 1 || list[0].ID != mine.ID {
		t.Fatalf("clinician list: %v %d", err, len(list))
	}
	// Another tenant: not found, never forbidden.
	stranger := authz.Actor{TenantID: synthOther, UserID: synthAdmin, Role: authz.RoleAdmin, MFAVerified: true}
	if _, err := f.svc.GetInvoice(ctx, stranger, mine.ID); code(err) != phiguard.ErrNotFound {
		t.Fatalf("cross tenant: %v", err)
	}
	if _, err := f.svc.GetQuote(ctx, desk, "not-a-uuid"); code(err) != phiguard.ErrNotFound {
		t.Fatalf("bad id: %v", err)
	}
	disabled := desk
	disabled.Disabled = true
	if _, err := f.svc.GetInvoice(ctx, disabled, mine.ID); code(err) != phiguard.ErrNotFound {
		t.Fatalf("disabled: %v", err)
	}
	// Documents' owner checks follow the same rules.
	if f.svc.OwnerExists(ctx, synthTenant, mine.ID) != nil || f.svc.OwnerExists(ctx, synthOther, mine.ID) == nil {
		t.Fatal("owner exists")
	}
	if f.svc.MayRead(ctx, clinician, other.ID) == nil || f.svc.MayWrite(ctx, desk, other.ID) != nil {
		t.Fatal("owner rules")
	}
}

func TestListsPageAndFilter(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var made []string
	for n := 0; n < 5; n++ {
		f.now = f.now.Add(time.Minute)
		i, _ := f.svc.CreateInvoice(ctx, desk, draft(synthCustomer))
		made = append(made, i.ID)
	}
	f.svc.CreateInvoice(ctx, desk, draft(synthCustomer2))
	page, err := f.svc.ListInvoices(ctx, desk, Filter{CustomerRef: synthCustomer, Limit: 3})
	if err != nil || len(page) != 3 || page[0].ID != made[4] {
		t.Fatalf("page 1: %v %d", err, len(page))
	}
	page2, _ := f.svc.ListInvoices(ctx, desk, Filter{CustomerRef: synthCustomer, Limit: 3, Cursor: page[2].ID})
	if len(page2) != 2 || page2[1].ID != made[0] {
		t.Fatalf("page 2: %d", len(page2))
	}
	if _, err := f.svc.ListInvoices(ctx, desk, Filter{CustomerRef: "SYNTH"}); code(err) != phiguard.ErrInvalid {
		t.Fatalf("bad filter: %v", err)
	}
	f.svc.IssueInvoice(ctx, desk, made[0])
	if is, _ := f.svc.ListInvoices(ctx, desk, Filter{Status: inv.InvoiceIssued}); len(is) != 1 {
		t.Fatalf("status filter: %d", len(is))
	}
	f.svc.CreateQuote(ctx, desk, draft(synthCustomer))
	if qs, err := f.svc.ListQuotes(ctx, desk, Filter{}); err != nil || len(qs) != 1 {
		t.Fatalf("quotes: %v %d", err, len(qs))
	}
}

// Rows made in the same instant still list in one fixed order, by id, and
// paging through them skips and repeats nothing.
func TestListsSameInstantOrderByID(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	made := map[string]bool{}
	for n := 0; n < 7; n++ {
		i, err := f.svc.CreateInvoice(ctx, desk, draft(synthCustomer))
		if err != nil {
			t.Fatal(err)
		}
		made[i.ID] = true
	}
	var got []string
	cursor := ""
	for pages := 0; pages < 10; pages++ {
		page, err := f.svc.ListInvoices(ctx, desk, Filter{CustomerRef: synthCustomer, Limit: 3, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		for _, i := range page {
			got = append(got, i.ID)
		}
		cursor = page[len(page)-1].ID
	}
	if len(got) != len(made) {
		t.Fatalf("listed %d of %d", len(got), len(made))
	}
	for n := range got {
		if !made[got[n]] {
			t.Fatalf("unknown or repeated id %s", got[n])
		}
		delete(made, got[n])
		if n > 0 && got[n] >= got[n-1] {
			t.Fatalf("not id-descending at %d", n)
		}
	}
	if page, _ := f.svc.ListInvoices(ctx, desk, Filter{Cursor: "00000000-0000-4000-8000-000000000000"}); len(page) != 0 {
		t.Fatalf("unknown cursor gave %d rows", len(page))
	}
}

func TestAuditCarriesIDsOnly(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	i, _ := f.svc.CreateInvoice(ctx, desk, draft(synthCustomer))
	f.svc.IssueInvoice(ctx, desk, i.ID)
	all, err := f.log.All(ctx, synthTenant)
	if err != nil {
		t.Fatal(err)
	}
	var issue bool
	for _, e := range all {
		// An id is a random uuid, which may hold any digits, so the amount
		// check ("190") reads the labels only, and an object id must be a uuid.
		if e.ObjectID != "" && !ids.IsUUID(e.ObjectID) {
			t.Fatalf("audit object id is not an id: %+v", e)
		}
		for _, s := range []string{e.Action, e.ObjectType, e.Outcome, e.Source} {
			if bytes.Contains([]byte(s), []byte("SYNTH")) || bytes.Contains([]byte(s), []byte("190")) {
				t.Fatalf("audit carries data: %+v", e)
			}
		}
		if e.Action == ActionInvoiceIssue && e.ObjectID == i.ID && e.ActorUserID == synthDesk {
			issue = true
		}
	}
	if !issue {
		t.Fatal("issue not audited")
	}
}

func TestFormatting(t *testing.T) {
	for m, want := range map[int64]string{0: "$0.00", 5: "$0.05", 19000: "$190.00", 123456789: "$1,234,567.89", -2500: "-$25.00"} {
		if got := Money(payments.Dollars(m)); got != want {
			t.Errorf("Money(%d) = %s", m, got)
		}
	}
	for q, want := range map[int64]string{1000: "1", 1500: "1.5", 1: "0.001", 250: "0.25", 12000: "12"} {
		if got := Quantity(q); got != want {
			t.Errorf("Quantity(%d) = %s", q, got)
		}
	}
	if !errors.Is(storeErr(ErrState), ErrInvalid) && code(storeErr(ErrState)) != phiguard.ErrInvalid {
		t.Fatal("state maps to invalid")
	}
}
