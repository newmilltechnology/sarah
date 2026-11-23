package invsvc

import (
	"context"
	"errors"
	"time"

	inv "newmill-platform/internal/modules/invoicing"
)

// Errors a Store returns.
var (
	// ErrMissing is a quote or invoice that is not in the tenant.
	ErrMissing = errors.New("invsvc: not found")
	// ErrState is a change the record's status does not allow, such as
	// editing an issued invoice or accepting a declined quote.
	ErrState = errors.New("invsvc: wrong state")
)

// Filter narrows a list. Status is a stored status; empty means any.
// Cursor is the id of the last record of the previous page.
type Filter struct {
	CustomerRef string
	AccountRef  string
	Status      inv.Status
	Limit       int
	Cursor      string
}

// MaxPage is the largest page a list returns.
const MaxPage = 100

// Store keeps quotes, invoices, their lines and the number counters. Every
// call names its tenant, and an implementation never returns another
// tenant's rows. Each method is one transaction.
type Store interface {
	InsertQuote(ctx context.Context, q inv.Quote) error
	GetQuote(ctx context.Context, tenantID, id string) (inv.Quote, error)
	// UpdateQuoteDraft replaces a draft's refs, text, expiry, lines and
	// total; ErrState unless it is a draft.
	UpdateQuoteDraft(ctx context.Context, q inv.Quote) error
	// SendQuote numbers a draft from the quote series and marks it sent;
	// ErrState unless it is a draft. expiresOn replaces the draft's when
	// the draft named none.
	SendQuote(ctx context.Context, tenantID, id, prefix string, sentOn, expiresOn time.Time) (inv.Quote, error)
	// DecideQuote accepts or declines a sent quote that has not expired as
	// of today; ErrState otherwise.
	DecideQuote(ctx context.Context, tenantID, id string, accept bool, by string, at, today time.Time) (inv.Quote, error)
	// ConvertQuote saves draft as the invoice of an accepted quote and links
	// the two. When the quote already has an invoice, that invoice comes
	// back with created false. ErrState unless the quote is accepted.
	ConvertQuote(ctx context.Context, tenantID, quoteID string, draft inv.Invoice) (inv.Invoice, bool, error)
	ListQuotes(ctx context.Context, tenantID string, f Filter) ([]inv.Quote, error)

	InsertInvoice(ctx context.Context, i inv.Invoice) error
	GetInvoice(ctx context.Context, tenantID, id string) (inv.Invoice, error)
	// UpdateInvoiceDraft is UpdateQuoteDraft for an invoice (DueOn).
	UpdateInvoiceDraft(ctx context.Context, i inv.Invoice) error
	// BeginIssue numbers a draft from the invoice series and marks it
	// issuing with its dates and charge id. An invoice already issuing or
	// issued comes back unchanged; a void one is ErrState. dueOn replaces
	// the draft's when the draft named none.
	BeginIssue(ctx context.Context, tenantID, id, prefix string, issuedOn, dueOn time.Time, chargeID string) (inv.Invoice, error)
	// FinishIssue moves issuing to issued; an issued invoice comes back
	// unchanged; anything else is ErrState.
	FinishIssue(ctx context.Context, tenantID, id string) (inv.Invoice, error)
	// SetPDF records the document holding an issued invoice's PDF.
	SetPDF(ctx context.Context, tenantID, id, documentID string) error
	// VoidInvoice marks an issued invoice void; ErrState otherwise.
	VoidInvoice(ctx context.Context, tenantID, id, by, reason string, at time.Time) (inv.Invoice, error)
	ListInvoices(ctx context.Context, tenantID string, f Filter) ([]inv.Invoice, error)
}
