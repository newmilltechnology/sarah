package invoicing

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/documents"
	invoicingm "newmill-platform/internal/modules/invoicing"
	"newmill-platform/internal/modules/invoicing/invsvc"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/paysvc"
	"newmill-platform/internal/modules/payments/processor/fakeproc"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/uploads"
)

// The module's shape; (its place in the build, after payments and
// documents, is the assembly's test.)
func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != invsvc.ServiceName || len(m.Requires) != 2 || m.Requires[0] != "payments" || m.Requires[1] != documents.Name ||
		m.Migrations == nil || m.Settings == nil || m.Data == nil {
		t.Fatalf("invoicing module %+v", m)
	}
	c := &module.Context{Deps: &server.Deps{}}
	if err := m.Data(c); err == nil {
		t.Fatal("Data built without payments and documents")
	}
}

const (
	invTestTenant   = "5c5c5c5c-0000-4000-8000-000000000101"
	invTestOther    = "5c5c5c5c-0000-4000-8000-000000000102"
	invTestDesk     = "5c5c5c5c-0000-4000-8000-0000000001f1"
	invTestCustomer = "5c5c5c5c-0000-4000-8000-0000000001d1"
)

var invTestNow = time.Date(2026, 11, 23, 4, 30, 0, 0, time.UTC)

type invTestPolicies struct{}

func (invTestPolicies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}}, nil
}

type invTestPayConfig struct{}

func (invTestPayConfig) Config(ctx context.Context, tenantID string) (payments.Config, error) {
	c := payments.DefaultConfig()
	c.Enabled = true
	return c, nil
}

type invTestNoPrices struct{}

func (invTestNoPrices) BookingPrice(ctx context.Context, tenantID, typeID string) (payments.Money, bool, error) {
	return payments.Money{}, false, nil
}

// The invoice PDF goes through documents end to end, in memory: issuing
// files it on invoicing.invoice/<id> through documents.Put and the core's
// upload path, documents reads it back through invoicing's own owner
// checks, and another business cannot. Synthetic data only.
func TestInvoicePDFThroughDocuments(t *testing.T) {
	ctx := context.Background()
	log := audit.NewMemoryStore()
	w := audit.NewWriter(log)
	clock := func() time.Time { return invTestNow }

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	blobs, err := uploads.NewBlobs(t.TempDir(), key)
	if err != nil {
		t.Fatal(err)
	}
	files, err := uploads.New(uploads.NewMemoryStore(), blobs, w, clock)
	if err != nil {
		t.Fatal(err)
	}
	docs, err := documents.New(documents.Deps{Store: documents.NewMemoryStore(), Writer: w,
		Owners: documents.NewRegistry(), Files: files, Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	if err := files.Register(docs.UploadKindDef()); err != nil {
		t.Fatal(err)
	}

	pay, err := paysvc.NewService(paysvc.NewMemoryStore(), invTestPolicies{}, w, fakeproc.New(), invTestPayConfig{}, invTestNoPrices{}, clock)
	if err != nil {
		t.Fatal(err)
	}
	reg := settings.NewRegistry()
	if err := reg.Register(invoicingm.Settings()...); err != nil {
		t.Fatal(err)
	}
	svc, err := invsvc.New(invsvc.Deps{Store: invsvc.NewMemoryStore(), Policies: invTestPolicies{}, Writer: w,
		Charges: pay, Files: invoicePDFs{docs: docs}, Config: &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()},
		Clock: clock, Zone: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	if err := addInvoiceOwner(docs, svc); err != nil {
		t.Fatal(err)
	}
	if err := addInvoiceOwner(docs, svc); err == nil {
		t.Fatal("the invoice owner registered twice")
	}

	desk := authz.Actor{TenantID: invTestTenant, UserID: invTestDesk, Role: authz.RoleFrontDesk, MFAVerified: true}
	i, err := svc.CreateInvoice(ctx, desk, invoicingm.Draft{CustomerRef: invTestCustomer, Title: "SYNTH work", Lines: []invoicingm.Line{
		{Description: "SYNTH session", QuantityMilli: 1000, UnitPrice: payments.Dollars(12000)}}})
	if err != nil {
		t.Fatal(err)
	}
	if i, err = svc.IssueInvoice(ctx, desk, i.ID); err != nil || i.PDFDocumentID == "" {
		t.Fatalf("issue: %v, pdf %q", err, i.PDFDocumentID)
	}
	d, err := docs.Get(ctx, desk, i.PDFDocumentID)
	if err != nil || d.Status() != documents.Ready || d.OwnerType != invoicingm.OwnerInvoice || d.OwnerID != i.ID ||
		d.ContentType != "application/pdf" || d.Title != "Invoice "+i.Number {
		t.Fatalf("document: %v %+v", err, d)
	}
	list, err := docs.List(ctx, desk, invoicingm.OwnerInvoice, i.ID)
	if err != nil || len(list) != 1 || list[0].ID != d.ID {
		t.Fatalf("list: %v %d", err, len(list))
	}
	f, rc, err := files.Open(ctx, desk, d.UploadID)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	body, err := io.ReadAll(rc)
	rc.Close()
	if err != nil || f.Size != d.Size || int64(len(body)) != d.Size || !bytes.HasPrefix(body, []byte("%PDF-")) {
		t.Fatalf("read: %v", err)
	}

	// Rendering again files a new document and points the invoice at it.
	again, err := svc.RenderPDF(ctx, desk, i.ID)
	if err != nil || again.PDFDocumentID == "" || again.PDFDocumentID == d.ID {
		t.Fatalf("render again: %v", err)
	}

	// Another business sees nothing.
	other := authz.Actor{TenantID: invTestOther, UserID: invTestDesk, Role: authz.RoleFrontDesk, MFAVerified: true}
	if _, err := docs.Get(ctx, other, d.ID); err == nil {
		t.Fatal("another business read the invoice PDF")
	}
	if _, err := docs.List(ctx, other, invoicingm.OwnerInvoice, i.ID); err == nil {
		t.Fatal("another business listed the invoice's documents")
	}
}
