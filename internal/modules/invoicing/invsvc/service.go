// Package invsvc is the invoicing module's service: quotes, their
// conversion to invoices, and issuing and voiding invoices. Issuing posts one
// payments charge; voiding voids it. Every call by a person goes through the
// core's guard on a P1 object and is audited by id only: an amount, a line
// or a note never enters the audit chain.
package invsvc

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/guard"
	"newmill-platform/internal/ids"
	inv "newmill-platform/internal/modules/invoicing"
	"newmill-platform/internal/modules/invoicing/invpdf"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/paysvc"
	"newmill-platform/internal/phiguard"
)

// ServiceName is the name the module publishes its *Service under.
const ServiceName = "invoicing"

// Audit labels.
const (
	ActionQuoteCreate   = "invoicing.quote_create"
	ActionQuoteUpdate   = "invoicing.quote_update"
	ActionQuoteSend     = "invoicing.quote_send"
	ActionQuoteAccept   = "invoicing.quote_accept"
	ActionQuoteDecline  = "invoicing.quote_decline"
	ActionQuoteConvert  = "invoicing.quote_convert"
	ActionInvoiceCreate = "invoicing.invoice_create"
	ActionInvoiceUpdate = "invoicing.invoice_update"
	ActionInvoiceIssue  = "invoicing.invoice_issue"
	ActionInvoiceVoid   = "invoicing.invoice_void"
	ActionInvoicePDF    = "invoicing.invoice_pdf"

	ObjectQuote   = "quote"
	ObjectInvoice = "invoice"

	OutcomeAllowed = "allowed"
	OutcomeDenied  = "denied"
	OutcomeFailed  = "failed"
	OutcomeError   = "error"

	auditSource = "invoicing"
)

// Errors a caller sees: codes only.
var (
	ErrInvalid   = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	ErrNotFound  = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	ErrForbidden = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	ErrInternal  = &phiguard.ClientError{Code: phiguard.ErrInternal}
)

// Charges is what invoicing uses of the payments service (*paysvc.Service).
type Charges interface {
	// PostCharge keeps the charge's id; a repeat of the id adds nothing.
	PostCharge(ctx context.Context, c payments.Charge) (payments.Charge, bool, error)
	VoidCharge(ctx context.Context, a authz.Actor, chargeID string) error
	// Ledger and AccountLedger give a party's charges and payments, for
	// an invoice's paid status.
	Ledger(ctx context.Context, a authz.Actor, customerID string) (paysvc.Ledger, error)
	AccountLedger(ctx context.Context, a authz.Actor, accountID string) (paysvc.Ledger, error)
}

// Files stores a PDF the server made on an owner record and returns the
// document's id: the documents module's Put, adapted in serverwire.
type Files interface {
	PutPDF(ctx context.Context, a authz.Actor, ownerType, ownerID, title string, body []byte) (string, error)
}

// BillTo gives the lines printed under "Bill to" for a customer or an
// account; the customers module supplies it later. Without one the PDF has
// no bill-to block.
type BillTo interface {
	BillTo(ctx context.Context, tenantID, customerRef, accountRef string) ([]string, error)
}

// Config reads a business's settings (*settings.Settings).
type Config interface {
	Get(ctx context.Context, tenantID, key string) (string, error)
}

// Deps are the service's dependencies. Files and BillTo may be nil.
type Deps struct {
	Store    Store
	Policies guard.Policies
	Writer   *audit.Writer
	Charges  Charges
	Files    Files
	BillTo   BillTo
	Config   Config
	Clock    func() time.Time
	// Zone is the business's time zone, for today's date; nil is UTC.
	Zone *time.Location
}

// Service is the invoicing module's service.
type Service struct {
	d     Deps
	guard *guard.Guard
}

// New returns a Service. Store, Policies, Writer, Charges and Config are
// required.
func New(d Deps) (*Service, error) {
	if d.Store == nil || d.Policies == nil || d.Writer == nil || d.Charges == nil || d.Config == nil {
		return nil, errors.New("invsvc: store, policies, audit writer, charges and config are required")
	}
	g, err := guard.New(d.Policies, d.Writer, auditSource)
	if err != nil {
		return nil, err
	}
	if d.Clock == nil {
		d.Clock = time.Now
	}
	if d.Zone == nil {
		d.Zone = time.UTC
	}
	return &Service{d: d, guard: g}, nil
}

// Today is the business's calendar date now, as midnight UTC.
func (s *Service) Today() time.Time { return inv.DateOf(s.d.Clock(), s.d.Zone) }

func (s *Service) record(ctx context.Context, a authz.Actor, action, objType, objID, outcome string) error {
	if err := s.d.Writer.Record(ctx, audit.Event{TenantID: a.TenantID, ActorUserID: a.UserID, Action: action,
		ObjectType: objType, ObjectID: objID, Outcome: outcome, Source: auditSource}); err != nil {
		return ErrInternal
	}
	return nil
}

func (s *Service) check(ctx context.Context, a authz.Actor, act authz.Action, objType, objID, customerRef string, hidden bool) error {
	return s.guard.Check(ctx, a.TenantID, a, act,
		authz.Object{TenantID: a.TenantID, Type: objType, ID: objID, ClientRef: customerRef},
		phiguard.P1, guard.CheckOptions{Hidden: hidden})
}

func (s *Service) notFound(ctx context.Context, a authz.Actor, objType, id string) error {
	if a.TenantID == "" {
		return ErrNotFound
	}
	return s.guard.NotFound(ctx, a.TenantID, a, authz.Object{TenantID: a.TenantID, Type: objType, ID: id})
}

func (s *Service) setting(ctx context.Context, tenantID, key string) (string, error) {
	v, err := s.d.Config.Get(ctx, tenantID, key)
	if err != nil {
		return "", ErrInternal
	}
	return v, nil
}

func (s *Service) days(ctx context.Context, tenantID, key string) (int, error) {
	v, err := s.setting(ctx, tenantID, key)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, ErrInternal
	}
	return n, nil
}

func (s *Service) prefix(ctx context.Context, tenantID, key string) (string, error) {
	p, err := s.setting(ctx, tenantID, key)
	if err != nil {
		return "", err
	}
	if !inv.ValidPrefix(p) {
		return "", ErrInvalid
	}
	return p, nil
}

// storeErr turns a store error into a caller's code.
func storeErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrMissing):
		return ErrNotFound
	case errors.Is(err, ErrState):
		return ErrInvalid
	}
	return ErrInternal
}

func header(a authz.Actor, id string, d inv.Draft, total payments.Money, now time.Time) inv.Header {
	return inv.Header{ID: id, TenantID: a.TenantID, CustomerRef: d.CustomerRef, AccountRef: d.AccountRef,
		BookingRef: d.BookingRef, Title: d.Title, Notes: d.Notes, Lines: d.Lines, Total: total,
		SourceType: d.SourceType, SourceRef: d.SourceRef, CreatedBy: a.UserID, CreatedAt: now.UTC(), Synthetic: true}
}

// create runs the checks shared by a new quote or invoice and returns its
// id, the cleaned draft and its total.
func (s *Service) create(ctx context.Context, a authz.Actor, objType, action string, d inv.Draft) (string, inv.Draft, payments.Money, error) {
	id, err := ids.NewUUID()
	if err != nil {
		return "", inv.Draft{}, payments.Money{}, ErrInternal
	}
	clean, total, err := d.Check()
	if err != nil {
		return "", inv.Draft{}, payments.Money{}, ErrInvalid
	}
	if err := s.check(ctx, a, authz.ActionWrite, objType, id, clean.CustomerRef, false); err != nil {
		return "", inv.Draft{}, payments.Money{}, err
	}
	if err := s.record(ctx, a, action, objType, id, OutcomeAllowed); err != nil {
		return "", inv.Draft{}, payments.Money{}, err
	}
	return id, clean, total, nil
}

// --- quotes ---

// CreateQuote files a draft quote.
func (s *Service) CreateQuote(ctx context.Context, a authz.Actor, d inv.Draft) (inv.Quote, error) {
	id, clean, total, err := s.create(ctx, a, ObjectQuote, ActionQuoteCreate, d)
	if err != nil {
		return inv.Quote{}, err
	}
	q := inv.Quote{Header: header(a, id, clean, total, s.d.Clock()), ExpiresOn: clean.Date}
	q.Status = inv.QuoteDraft
	if err := s.d.Store.InsertQuote(ctx, q); err != nil {
		_ = s.record(ctx, a, ActionQuoteCreate, ObjectQuote, id, OutcomeError)
		return inv.Quote{}, ErrInternal
	}
	return q, nil
}

// loadQuote reads a quote and runs the core's check for act on it. A quote
// the actor may not see is not found.
func (s *Service) loadQuote(ctx context.Context, a authz.Actor, act authz.Action, id string) (inv.Quote, error) {
	if !ids.IsUUID(id) || a.TenantID == "" {
		return inv.Quote{}, ErrNotFound
	}
	q, err := s.d.Store.GetQuote(ctx, a.TenantID, id)
	if errors.Is(err, ErrMissing) {
		return inv.Quote{}, s.notFound(ctx, a, ObjectQuote, id)
	}
	if err != nil {
		return inv.Quote{}, ErrInternal
	}
	if err := s.check(ctx, a, act, ObjectQuote, id, q.CustomerRef, true); err != nil {
		return inv.Quote{}, err
	}
	return q, nil
}

// GetQuote returns one quote.
func (s *Service) GetQuote(ctx context.Context, a authz.Actor, id string) (inv.Quote, error) {
	return s.loadQuote(ctx, a, authz.ActionRead, id)
}

// UpdateQuote replaces a draft quote's content. The new content is checked
// against the core's rule for both its old and its new customer.
func (s *Service) UpdateQuote(ctx context.Context, a authz.Actor, id string, d inv.Draft) (inv.Quote, error) {
	q, err := s.loadQuote(ctx, a, authz.ActionWrite, id)
	if err != nil {
		return inv.Quote{}, err
	}
	clean, total, err := d.Check()
	if err != nil {
		return inv.Quote{}, ErrInvalid
	}
	if clean.CustomerRef != q.CustomerRef {
		if err := s.check(ctx, a, authz.ActionWrite, ObjectQuote, id, clean.CustomerRef, false); err != nil {
			return inv.Quote{}, err
		}
	}
	if q.Status != inv.QuoteDraft {
		_ = s.record(ctx, a, ActionQuoteUpdate, ObjectQuote, id, OutcomeDenied)
		return inv.Quote{}, ErrInvalid
	}
	if err := s.record(ctx, a, ActionQuoteUpdate, ObjectQuote, id, OutcomeAllowed); err != nil {
		return inv.Quote{}, err
	}
	h := header(a, id, clean, total, q.CreatedAt)
	h.CreatedBy, h.Status = q.CreatedBy, q.Status
	q.Header, q.ExpiresOn = h, clean.Date
	if err := s.d.Store.UpdateQuoteDraft(ctx, q); err != nil {
		_ = s.record(ctx, a, ActionQuoteUpdate, ObjectQuote, id, OutcomeError)
		return inv.Quote{}, storeErr(err)
	}
	return q, nil
}

// SendQuote numbers a draft quote and marks it sent. It has to have at
// least one line. Its expiry is the draft's own date, or today plus the
// business's quote_valid_days.
func (s *Service) SendQuote(ctx context.Context, a authz.Actor, id string) (inv.Quote, error) {
	q, err := s.loadQuote(ctx, a, authz.ActionWrite, id)
	if err != nil {
		return inv.Quote{}, err
	}
	if q.Status != inv.QuoteDraft || len(q.Lines) == 0 {
		_ = s.record(ctx, a, ActionQuoteSend, ObjectQuote, id, OutcomeDenied)
		return inv.Quote{}, ErrInvalid
	}
	prefix, err := s.prefix(ctx, a.TenantID, inv.KeyQuotePrefix)
	if err != nil {
		return inv.Quote{}, err
	}
	valid, err := s.days(ctx, a.TenantID, inv.KeyQuoteValidDays)
	if err != nil {
		return inv.Quote{}, err
	}
	today := s.Today()
	if !q.ExpiresOn.IsZero() && q.ExpiresOn.Before(today) {
		_ = s.record(ctx, a, ActionQuoteSend, ObjectQuote, id, OutcomeDenied)
		return inv.Quote{}, ErrInvalid
	}
	if err := s.record(ctx, a, ActionQuoteSend, ObjectQuote, id, OutcomeAllowed); err != nil {
		return inv.Quote{}, err
	}
	out, err := s.d.Store.SendQuote(ctx, a.TenantID, id, prefix, today, today.AddDate(0, 0, valid))
	if err != nil {
		_ = s.record(ctx, a, ActionQuoteSend, ObjectQuote, id, OutcomeError)
		return inv.Quote{}, storeErr(err)
	}
	return out, nil
}

// AcceptQuote records the customer's yes to a sent quote that has not
// expired, as given to a member of staff.
func (s *Service) AcceptQuote(ctx context.Context, a authz.Actor, id string) (inv.Quote, error) {
	return s.decide(ctx, a, id, true)
}

// DeclineQuote records the customer's no.
func (s *Service) DeclineQuote(ctx context.Context, a authz.Actor, id string) (inv.Quote, error) {
	return s.decide(ctx, a, id, false)
}

func (s *Service) decide(ctx context.Context, a authz.Actor, id string, accept bool) (inv.Quote, error) {
	action := ActionQuoteDecline
	if accept {
		action = ActionQuoteAccept
	}
	q, err := s.loadQuote(ctx, a, authz.ActionWrite, id)
	if err != nil {
		return inv.Quote{}, err
	}
	today := s.Today()
	if q.State(today) != inv.QuoteSent {
		_ = s.record(ctx, a, action, ObjectQuote, id, OutcomeDenied)
		return inv.Quote{}, ErrInvalid
	}
	if err := s.record(ctx, a, action, ObjectQuote, id, OutcomeAllowed); err != nil {
		return inv.Quote{}, err
	}
	out, err := s.d.Store.DecideQuote(ctx, a.TenantID, id, accept, a.UserID, s.d.Clock().UTC(), today)
	if err != nil {
		_ = s.record(ctx, a, action, ObjectQuote, id, OutcomeError)
		return inv.Quote{}, storeErr(err)
	}
	return out, nil
}

// ConvertQuote makes a draft invoice from an accepted quote: its refs, title,
// notes, source and a copy of its lines. A second call returns the same
// invoice with created false.
func (s *Service) ConvertQuote(ctx context.Context, a authz.Actor, id string) (inv.Invoice, bool, error) {
	q, err := s.loadQuote(ctx, a, authz.ActionWrite, id)
	if err != nil {
		return inv.Invoice{}, false, err
	}
	if q.Status != inv.QuoteAccepted {
		_ = s.record(ctx, a, ActionQuoteConvert, ObjectQuote, id, OutcomeDenied)
		return inv.Invoice{}, false, ErrInvalid
	}
	newID, err := ids.NewUUID()
	if err != nil {
		return inv.Invoice{}, false, ErrInternal
	}
	if q.InvoiceID == "" {
		// A new invoice is a write on a new object.
		if err := s.check(ctx, a, authz.ActionWrite, ObjectInvoice, newID, q.CustomerRef, false); err != nil {
			return inv.Invoice{}, false, err
		}
	}
	if err := s.record(ctx, a, ActionQuoteConvert, ObjectQuote, id, OutcomeAllowed); err != nil {
		return inv.Invoice{}, false, err
	}
	h := q.Header
	h.ID, h.Number, h.Status, h.CreatedBy, h.CreatedAt = newID, "", inv.InvoiceDraft, a.UserID, s.d.Clock().UTC()
	h.Lines = append([]inv.Line(nil), q.Lines...)
	out, created, err := s.d.Store.ConvertQuote(ctx, a.TenantID, id, inv.Invoice{Header: h, QuoteID: id})
	if err != nil {
		_ = s.record(ctx, a, ActionQuoteConvert, ObjectQuote, id, OutcomeError)
		return inv.Invoice{}, false, storeErr(err)
	}
	if created {
		if err := s.record(ctx, a, ActionInvoiceCreate, ObjectInvoice, out.ID, OutcomeAllowed); err != nil {
			return inv.Invoice{}, false, err
		}
	}
	return out, created, nil
}

// ListQuotes returns a page of quotes, newest first, that the actor may read.
// Each listed quote's customer is checked; a quote the actor may not read
// is left out.
func (s *Service) ListQuotes(ctx context.Context, a authz.Actor, f Filter) ([]inv.Quote, error) {
	f, err := s.filter(ctx, a, ObjectQuote, f)
	if err != nil {
		return nil, err
	}
	qs, err := s.d.Store.ListQuotes(ctx, a.TenantID, f)
	if err != nil {
		return nil, storeErr(err)
	}
	out := qs[:0]
	for _, q := range qs {
		if s.check(ctx, a, authz.ActionRead, ObjectQuote, q.ID, q.CustomerRef, true) == nil {
			out = append(out, q)
		}
	}
	return out, nil
}

// filter checks a list's filter and runs the core's read check on the list.
func (s *Service) filter(ctx context.Context, a authz.Actor, objType string, f Filter) (Filter, error) {
	if a.TenantID == "" {
		return Filter{}, ErrNotFound
	}
	for _, v := range []string{f.CustomerRef, f.AccountRef, f.Cursor} {
		if v != "" && !ids.IsUUID(v) {
			return Filter{}, ErrInvalid
		}
	}
	if f.Limit <= 0 || f.Limit > MaxPage {
		f.Limit = MaxPage
	}
	// A list for one customer is checked as a read of that customer's
	// records. A list across customers is not refused as a whole: each row
	// is checked on its own below, so staff limited to some customers see theirs.
	if f.CustomerRef != "" {
		if err := s.check(ctx, a, authz.ActionRead, objType, "", f.CustomerRef, false); err != nil {
			return Filter{}, err
		}
	}
	return f, nil
}

// --- invoices ---

// CreateInvoice files a draft invoice.
func (s *Service) CreateInvoice(ctx context.Context, a authz.Actor, d inv.Draft) (inv.Invoice, error) {
	id, clean, total, err := s.create(ctx, a, ObjectInvoice, ActionInvoiceCreate, d)
	if err != nil {
		return inv.Invoice{}, err
	}
	i := inv.Invoice{Header: header(a, id, clean, total, s.d.Clock()), DueOn: clean.Date}
	i.Status = inv.InvoiceDraft
	if err := s.d.Store.InsertInvoice(ctx, i); err != nil {
		_ = s.record(ctx, a, ActionInvoiceCreate, ObjectInvoice, id, OutcomeError)
		return inv.Invoice{}, ErrInternal
	}
	return i, nil
}

func (s *Service) loadInvoice(ctx context.Context, a authz.Actor, act authz.Action, id string) (inv.Invoice, error) {
	if !ids.IsUUID(id) || a.TenantID == "" {
		return inv.Invoice{}, ErrNotFound
	}
	i, err := s.d.Store.GetInvoice(ctx, a.TenantID, id)
	if errors.Is(err, ErrMissing) {
		return inv.Invoice{}, s.notFound(ctx, a, ObjectInvoice, id)
	}
	if err != nil {
		return inv.Invoice{}, ErrInternal
	}
	if err := s.check(ctx, a, act, ObjectInvoice, id, i.CustomerRef, true); err != nil {
		return inv.Invoice{}, err
	}
	return i, nil
}

// GetInvoice returns one invoice.
func (s *Service) GetInvoice(ctx context.Context, a authz.Actor, id string) (inv.Invoice, error) {
	return s.loadInvoice(ctx, a, authz.ActionRead, id)
}

// UpdateInvoice replaces a draft invoice's content.
func (s *Service) UpdateInvoice(ctx context.Context, a authz.Actor, id string, d inv.Draft) (inv.Invoice, error) {
	i, err := s.loadInvoice(ctx, a, authz.ActionWrite, id)
	if err != nil {
		return inv.Invoice{}, err
	}
	clean, total, err := d.Check()
	if err != nil {
		return inv.Invoice{}, ErrInvalid
	}
	if clean.CustomerRef != i.CustomerRef {
		if err := s.check(ctx, a, authz.ActionWrite, ObjectInvoice, id, clean.CustomerRef, false); err != nil {
			return inv.Invoice{}, err
		}
	}
	if i.Status != inv.InvoiceDraft {
		_ = s.record(ctx, a, ActionInvoiceUpdate, ObjectInvoice, id, OutcomeDenied)
		return inv.Invoice{}, ErrInvalid
	}
	if err := s.record(ctx, a, ActionInvoiceUpdate, ObjectInvoice, id, OutcomeAllowed); err != nil {
		return inv.Invoice{}, err
	}
	h := header(a, id, clean, total, i.CreatedAt)
	h.CreatedBy, h.Status = i.CreatedBy, i.Status
	i.Header, i.DueOn = h, clean.Date
	if err := s.d.Store.UpdateInvoiceDraft(ctx, i); err != nil {
		_ = s.record(ctx, a, ActionInvoiceUpdate, ObjectInvoice, id, OutcomeError)
		return inv.Invoice{}, storeErr(err)
	}
	return i, nil
}

// IssueInvoice numbers a draft invoice, posts its charge to payments and
// marks it issued, then makes its PDF. It is safe to call again: an invoice
// left issuing by a failure is finished, and an issued one is returned as
// it is. A PDF that fails leaves the invoice issued without one; RenderPDF
// makes it again.
//
// The charge carries the invoice's customer and account but not its
// booking: payments keeps one charge of a kind per booking, and a second
// invoice for the same booking must not be taken for a repeat.
func (s *Service) IssueInvoice(ctx context.Context, a authz.Actor, id string) (inv.Invoice, error) {
	i, err := s.loadInvoice(ctx, a, authz.ActionWrite, id)
	if err != nil {
		return inv.Invoice{}, err
	}
	switch i.Status {
	case inv.InvoiceIssued:
		return i, nil
	case inv.InvoiceVoid:
		_ = s.record(ctx, a, ActionInvoiceIssue, ObjectInvoice, id, OutcomeDenied)
		return inv.Invoice{}, ErrInvalid
	case inv.InvoiceDraft:
		if len(i.Lines) == 0 || i.Total.Cents <= 0 {
			_ = s.record(ctx, a, ActionInvoiceIssue, ObjectInvoice, id, OutcomeDenied)
			return inv.Invoice{}, ErrInvalid
		}
	}
	prefix, err := s.prefix(ctx, a.TenantID, inv.KeyInvoicePrefix)
	if err != nil {
		return inv.Invoice{}, err
	}
	dueDays, err := s.days(ctx, a.TenantID, inv.KeyDueDays)
	if err != nil {
		return inv.Invoice{}, err
	}
	today := s.Today()
	if i.Status == inv.InvoiceDraft && !i.DueOn.IsZero() && i.DueOn.Before(today) {
		_ = s.record(ctx, a, ActionInvoiceIssue, ObjectInvoice, id, OutcomeDenied)
		return inv.Invoice{}, ErrInvalid
	}
	chargeID, err := ids.NewUUID()
	if err != nil {
		return inv.Invoice{}, ErrInternal
	}
	if err := s.record(ctx, a, ActionInvoiceIssue, ObjectInvoice, id, OutcomeAllowed); err != nil {
		return inv.Invoice{}, err
	}
	i, err = s.d.Store.BeginIssue(ctx, a.TenantID, id, prefix, today, today.AddDate(0, 0, dueDays), chargeID)
	if err != nil {
		_ = s.record(ctx, a, ActionInvoiceIssue, ObjectInvoice, id, OutcomeError)
		return inv.Invoice{}, storeErr(err)
	}
	if i.Status == inv.InvoiceIssuing {
		c := payments.Charge{ID: i.ChargeID, TenantID: i.TenantID, CustomerRef: i.CustomerRef, AccountRef: i.AccountRef,
			Kind: inv.ChargeKind, DueOn: i.DueOn, Amount: i.Total, Synthetic: i.Synthetic, CreatedAt: s.d.Clock().UTC()}
		if _, _, err := s.d.Charges.PostCharge(ctx, c); err != nil {
			_ = s.record(ctx, a, ActionInvoiceIssue, ObjectInvoice, id, OutcomeFailed)
			return inv.Invoice{}, phiguard.ClientOf(err)
		}
		if i, err = s.d.Store.FinishIssue(ctx, a.TenantID, id); err != nil {
			_ = s.record(ctx, a, ActionInvoiceIssue, ObjectInvoice, id, OutcomeError)
			return inv.Invoice{}, storeErr(err)
		}
	}
	if i.PDFDocumentID == "" {
		if out, err := s.pdf(ctx, a, i); err == nil {
			i = out
		}
	}
	return i, nil
}

// RenderPDF makes an issued invoice's PDF again and stores it as a new
// document; the invoice points at the newest one.
func (s *Service) RenderPDF(ctx context.Context, a authz.Actor, id string) (inv.Invoice, error) {
	i, err := s.loadInvoice(ctx, a, authz.ActionWrite, id)
	if err != nil {
		return inv.Invoice{}, err
	}
	if i.Status != inv.InvoiceIssued {
		_ = s.record(ctx, a, ActionInvoicePDF, ObjectInvoice, id, OutcomeDenied)
		return inv.Invoice{}, ErrInvalid
	}
	return s.pdf(ctx, a, i)
}

func (s *Service) pdf(ctx context.Context, a authz.Actor, i inv.Invoice) (inv.Invoice, error) {
	if s.d.Files == nil {
		_ = s.record(ctx, a, ActionInvoicePDF, ObjectInvoice, i.ID, OutcomeFailed)
		return inv.Invoice{}, ErrInternal
	}
	body, err := s.renderInvoice(ctx, i)
	if err != nil {
		_ = s.record(ctx, a, ActionInvoicePDF, ObjectInvoice, i.ID, OutcomeFailed)
		return inv.Invoice{}, ErrInternal
	}
	if err := s.record(ctx, a, ActionInvoicePDF, ObjectInvoice, i.ID, OutcomeAllowed); err != nil {
		return inv.Invoice{}, err
	}
	docID, err := s.d.Files.PutPDF(ctx, a, inv.OwnerInvoice, i.ID, "Invoice "+i.Number, body)
	if err != nil {
		_ = s.record(ctx, a, ActionInvoicePDF, ObjectInvoice, i.ID, OutcomeFailed)
		return inv.Invoice{}, phiguard.ClientOf(err)
	}
	if err := s.d.Store.SetPDF(ctx, a.TenantID, i.ID, docID); err != nil {
		_ = s.record(ctx, a, ActionInvoicePDF, ObjectInvoice, i.ID, OutcomeError)
		return inv.Invoice{}, storeErr(err)
	}
	i.PDFDocumentID = docID
	return i, nil
}

// Money prints m as "$1,234.56" (USD is the only currency).
func Money(m payments.Money) string {
	c := m.Cents
	neg := c < 0
	if neg {
		c = -c
	}
	whole := strconv.FormatInt(c/100, 10)
	var b strings.Builder
	for i, r := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	s := fmt.Sprintf("$%s.%02d", b.String(), c%100)
	if neg {
		return "-" + s
	}
	return s
}

// Quantity prints thousandths as a plain number: 1500 is "1.5".
func Quantity(milli int64) string {
	s := fmt.Sprintf("%d.%03d", milli/1000, milli%1000)
	return strings.TrimRight(strings.TrimRight(s, "0"), ".")
}

func (s *Service) renderInvoice(ctx context.Context, i inv.Invoice) ([]byte, error) {
	get := func(key string) string { v, _ := s.d.Config.Get(ctx, i.TenantID, key); return v }
	d := invpdf.Doc{Paper: invpdf.Letter, Heading: "Invoice", BusinessName: get(inv.KeyBusinessName),
		Title: i.Title, Total: Money(i.Total), Notes: i.Notes,
		Meta: [][2]string{{"Number", i.Number}, {"Issued", i.IssuedOn.Format(time.DateOnly)}, {"Due", i.DueOn.Format(time.DateOnly)}}}
	if get(inv.KeyPaper) == inv.PaperA4 {
		d.Paper = invpdf.A4
	}
	for _, line := range strings.Split(get(inv.KeyBusinessAddress), "|") {
		if line = strings.TrimSpace(line); line != "" {
			d.BusinessAddress = append(d.BusinessAddress, line)
		}
	}
	if s.d.BillTo != nil {
		lines, err := s.d.BillTo.BillTo(ctx, i.TenantID, i.CustomerRef, i.AccountRef)
		if err != nil {
			return nil, err
		}
		d.BillTo = lines
	}
	for _, l := range i.Lines {
		d.Rows = append(d.Rows, invpdf.Row{Description: l.Description, Quantity: Quantity(l.QuantityMilli),
			UnitPrice: Money(l.UnitPrice), Amount: Money(l.Amount)})
	}
	return invpdf.Render(d)
}

// VoidInvoice voids an issued invoice and its payments charge. Administrator
// only. The number is kept. Run again after a failure, it finishes: a charge
// already voided is not an error here.
func (s *Service) VoidInvoice(ctx context.Context, a authz.Actor, id, reason string) (inv.Invoice, error) {
	i, err := s.loadInvoice(ctx, a, authz.ActionWrite, id)
	if err != nil {
		return inv.Invoice{}, err
	}
	if a.Role != authz.RoleAdmin {
		_ = s.record(ctx, a, ActionInvoiceVoid, ObjectInvoice, id, OutcomeDenied)
		return inv.Invoice{}, ErrForbidden
	}
	reason, err = inv.CheckVoidReason(reason)
	if err != nil || i.Status != inv.InvoiceIssued {
		_ = s.record(ctx, a, ActionInvoiceVoid, ObjectInvoice, id, OutcomeDenied)
		return inv.Invoice{}, ErrInvalid
	}
	if err := s.record(ctx, a, ActionInvoiceVoid, ObjectInvoice, id, OutcomeAllowed); err != nil {
		return inv.Invoice{}, err
	}
	// paysvc answers invalid for a charge already voided, the only invalid
	// case for a well-formed id; that is a retry finishing.
	if err := s.d.Charges.VoidCharge(ctx, a, i.ChargeID); err != nil && phiguard.ClientOf(err).Code != phiguard.ErrInvalid {
		_ = s.record(ctx, a, ActionInvoiceVoid, ObjectInvoice, id, OutcomeFailed)
		return inv.Invoice{}, phiguard.ClientOf(err)
	}
	out, err := s.d.Store.VoidInvoice(ctx, a.TenantID, id, a.UserID, reason, s.d.Clock().UTC())
	if err != nil {
		_ = s.record(ctx, a, ActionInvoiceVoid, ObjectInvoice, id, OutcomeError)
		return inv.Invoice{}, storeErr(err)
	}
	return out, nil
}

// ListInvoices returns a page of invoices, newest first, that the actor may
// read.
func (s *Service) ListInvoices(ctx context.Context, a authz.Actor, f Filter) ([]inv.Invoice, error) {
	f, err := s.filter(ctx, a, ObjectInvoice, f)
	if err != nil {
		return nil, err
	}
	is, err := s.d.Store.ListInvoices(ctx, a.TenantID, f)
	if err != nil {
		return nil, storeErr(err)
	}
	out := is[:0]
	for _, i := range is {
		if s.check(ctx, a, authz.ActionRead, ObjectInvoice, i.ID, i.CustomerRef, true) == nil {
			out = append(out, i)
		}
	}
	return out, nil
}

// --- documents owner ---

// OwnerExists reports whether ownerID is an invoice of the tenant, for the
// documents module's owner registry.
func (s *Service) OwnerExists(ctx context.Context, tenantID, ownerID string) error {
	if !ids.IsUUID(ownerID) {
		return ErrNotFound
	}
	if _, err := s.d.Store.GetInvoice(ctx, tenantID, ownerID); err != nil {
		return storeErr(err)
	}
	return nil
}

// MayRead is the module's own read rule on an invoice, for documents.
func (s *Service) MayRead(ctx context.Context, a authz.Actor, ownerID string) error {
	_, err := s.loadInvoice(ctx, a, authz.ActionRead, ownerID)
	return err
}

// MayWrite is the module's own write rule on an invoice, for documents.
func (s *Service) MayWrite(ctx context.Context, a authz.Actor, ownerID string) error {
	_, err := s.loadInvoice(ctx, a, authz.ActionWrite, ownerID)
	return err
}
