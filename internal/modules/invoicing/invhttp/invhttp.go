// Package invhttp is the invoicing module's staff routes. Each handler gets
// the signed-in caller from the core, passes it to the service, which
// decides and audits, and answers JSON; an error answers its code only.
// No file bytes pass these routes: an invoice's PDF opens through documents
// and the core's uploads route.
package invhttp

import (
	"context"
	"net/http"
	"time"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	inv "newmill-platform/internal/modules/invoicing"
	"newmill-platform/internal/modules/invoicing/invsvc"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/phiguard"
)

// DraftBodyBytes is the body limit of a create or update: 100 lines of 200
// characters fit well inside it.
const DraftBodyBytes = 64 << 10

// Routes returns the module's staff routes over svc.
func Routes(svc *invsvc.Service) []apihttp.Route {
	h := handlers{svc: svc}
	return []apihttp.Route{
		{Pattern: "POST /v1/quotes", Handler: h.createQuote, MaxBody: DraftBodyBytes},
		{Pattern: "GET /v1/quotes", Handler: h.listQuotes},
		{Pattern: "GET /v1/quotes/{id}", Handler: h.getQuote},
		{Pattern: "PUT /v1/quotes/{id}", Handler: h.updateQuote, MaxBody: DraftBodyBytes},
		{Pattern: "POST /v1/quotes/{id}/send", Handler: h.quoteStep(svc.SendQuote)},
		{Pattern: "POST /v1/quotes/{id}/accept", Handler: h.quoteStep(svc.AcceptQuote)},
		{Pattern: "POST /v1/quotes/{id}/decline", Handler: h.quoteStep(svc.DeclineQuote)},
		{Pattern: "POST /v1/quotes/{id}/convert", Handler: h.convertQuote},
		{Pattern: "POST /v1/invoices", Handler: h.createInvoice, MaxBody: DraftBodyBytes},
		{Pattern: "GET /v1/invoices", Handler: h.listInvoices},
		{Pattern: "GET /v1/invoices/{id}", Handler: h.getInvoice},
		{Pattern: "PUT /v1/invoices/{id}", Handler: h.updateInvoice, MaxBody: DraftBodyBytes},
		{Pattern: "POST /v1/invoices/{id}/issue", Handler: h.invoiceStep(svc.IssueInvoice)},
		{Pattern: "POST /v1/invoices/{id}/pdf", Handler: h.invoiceStep(svc.RenderPDF)},
		{Pattern: "POST /v1/invoices/{id}/void", Handler: h.voidInvoice},
		{Pattern: "GET /v1/invoices/{id}/payment", Handler: h.invoicePayment},
	}
}

type handlers struct{ svc *invsvc.Service }

// --- wire shapes ---

// LineJSON is one line, in and out. amount_cents is ignored on the way in.
type LineJSON struct {
	Description    string `json:"description"`
	QuantityMilli  int64  `json:"quantity_milli"`
	UnitPriceCents int64  `json:"unit_price_cents"`
	AmountCents    int64  `json:"amount_cents,omitempty"`
}

type draftBase struct {
	CustomerRef string     `json:"customer_ref"`
	AccountRef  string     `json:"account_ref"`
	BookingRef  string     `json:"booking_ref"`
	Title       string     `json:"title"`
	Notes       string     `json:"notes"`
	Lines       []LineJSON `json:"lines"`
	SourceType  string     `json:"source_type"`
	SourceRef   string     `json:"source_ref"`
}

type quoteBody struct {
	draftBase
	ExpiresOn string `json:"expires_on"`
}

type invoiceBody struct {
	draftBase
	DueOn string `json:"due_on"`
}

func (b draftBase) draft(date string) (inv.Draft, bool) {
	d := inv.Draft{CustomerRef: b.CustomerRef, AccountRef: b.AccountRef, BookingRef: b.BookingRef, Title: b.Title,
		Notes: b.Notes, SourceType: b.SourceType, SourceRef: b.SourceRef}
	if len(b.Lines) > inv.MaxLines {
		return inv.Draft{}, false
	}
	for _, l := range b.Lines {
		d.Lines = append(d.Lines, inv.Line{Description: l.Description, QuantityMilli: l.QuantityMilli, UnitPrice: payments.Dollars(l.UnitPriceCents)})
	}
	if date != "" {
		t, err := time.Parse(time.DateOnly, date)
		if err != nil {
			return inv.Draft{}, false
		}
		d.Date = t
	}
	return d, true
}

func dateJSON(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.DateOnly)
}

func stampJSON(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

type headerJSON struct {
	ID          string     `json:"id"`
	Number      string     `json:"number"`
	Status      string     `json:"status"`
	CustomerRef string     `json:"customer_ref"`
	AccountRef  string     `json:"account_ref"`
	BookingRef  string     `json:"booking_ref"`
	Title       string     `json:"title"`
	Notes       string     `json:"notes"`
	Lines       []LineJSON `json:"lines"`
	TotalCents  int64      `json:"total_cents"`
	Currency    string     `json:"currency"`
	SourceType  string     `json:"source_type"`
	SourceRef   string     `json:"source_ref"`
	CreatedBy   string     `json:"created_by"`
	CreatedAt   string     `json:"created_at"`
}

// QuoteJSON is a quote as the API shows it; status is "expired" for a sent
// quote past its expiry date.
type QuoteJSON struct {
	headerJSON
	SentOn     string `json:"sent_on"`
	ExpiresOn  string `json:"expires_on"`
	AcceptedBy string `json:"accepted_by"`
	AcceptedAt string `json:"accepted_at"`
	DeclinedBy string `json:"declined_by"`
	DeclinedAt string `json:"declined_at"`
	InvoiceID  string `json:"invoice_id"`
}

// InvoiceJSON is an invoice as the API shows it.
type InvoiceJSON struct {
	headerJSON
	IssuedOn      string `json:"issued_on"`
	DueOn         string `json:"due_on"`
	QuoteID       string `json:"quote_id"`
	ChargeID      string `json:"charge_id"`
	PDFDocumentID string `json:"pdf_document_id"`
	VoidedBy      string `json:"voided_by"`
	VoidedAt      string `json:"voided_at"`
	VoidReason    string `json:"void_reason"`
}

func header(h inv.Header, status inv.Status) headerJSON {
	out := headerJSON{ID: h.ID, Number: h.Number, Status: string(status), CustomerRef: h.CustomerRef, AccountRef: h.AccountRef,
		BookingRef: h.BookingRef, Title: h.Title, Notes: h.Notes, Lines: []LineJSON{}, TotalCents: h.Total.Cents,
		Currency: h.Total.Currency, SourceType: h.SourceType, SourceRef: h.SourceRef, CreatedBy: h.CreatedBy,
		CreatedAt: h.CreatedAt.UTC().Format(time.RFC3339)}
	for _, l := range h.Lines {
		out.Lines = append(out.Lines, LineJSON{Description: l.Description, QuantityMilli: l.QuantityMilli,
			UnitPriceCents: l.UnitPrice.Cents, AmountCents: l.Amount.Cents})
	}
	return out
}

func quoteJSON(q inv.Quote, today time.Time) QuoteJSON {
	return QuoteJSON{headerJSON: header(q.Header, q.State(today)), SentOn: dateJSON(q.SentOn), ExpiresOn: dateJSON(q.ExpiresOn),
		AcceptedBy: q.AcceptedBy, AcceptedAt: stampJSON(q.AcceptedAt), DeclinedBy: q.DeclinedBy, DeclinedAt: stampJSON(q.DeclinedAt),
		InvoiceID: q.InvoiceID}
}

func invoiceJSON(i inv.Invoice) InvoiceJSON {
	return InvoiceJSON{headerJSON: header(i.Header, i.Status), IssuedOn: dateJSON(i.IssuedOn), DueOn: dateJSON(i.DueOn),
		QuoteID: i.QuoteID, ChargeID: i.ChargeID, PDFDocumentID: i.PDFDocumentID, VoidedBy: i.VoidedBy,
		VoidedAt: stampJSON(i.VoidedAt), VoidReason: i.VoidReason}
}

func invalid(w http.ResponseWriter) {
	apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
}

// filter reads a list's query: customer_ref, account_ref, status, limit
// (1 to 100) and cursor.
func filter(r *http.Request) (invsvc.Filter, bool) {
	q := r.URL.Query()
	f := invsvc.Filter{CustomerRef: q.Get("customer_ref"), AccountRef: q.Get("account_ref"), Status: inv.Status(q.Get("status")), Cursor: q.Get("cursor")}
	if v := q.Get("limit"); v != "" {
		n := 0
		for _, c := range v {
			if c < '0' || c > '9' || n > invsvc.MaxPage {
				return invsvc.Filter{}, false
			}
			n = n*10 + int(c-'0')
		}
		if n < 1 || n > invsvc.MaxPage {
			return invsvc.Filter{}, false
		}
		f.Limit = n
	}
	return f, true
}

func nextCursor(n, limit int, last string) string {
	if limit <= 0 {
		limit = invsvc.MaxPage
	}
	if n < limit {
		return ""
	}
	return last
}

// --- quotes ---

func (h handlers) createQuote(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var b quoteBody
	if !apihttp.DecodeJSON(w, r, &b, DraftBodyBytes) {
		invalid(w)
		return
	}
	d, ok := b.draft(b.ExpiresOn)
	if !ok {
		invalid(w)
		return
	}
	q, err := h.svc.CreateQuote(r.Context(), a, d)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, map[string]any{"quote": quoteJSON(q, h.svc.Today())})
}

func (h handlers) updateQuote(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var b quoteBody
	if !apihttp.DecodeJSON(w, r, &b, DraftBodyBytes) {
		invalid(w)
		return
	}
	d, ok := b.draft(b.ExpiresOn)
	if !ok {
		invalid(w)
		return
	}
	q, err := h.svc.UpdateQuote(r.Context(), a, id, d)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"quote": quoteJSON(q, h.svc.Today())})
}

func (h handlers) getQuote(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	q, err := h.svc.GetQuote(r.Context(), a, id)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"quote": quoteJSON(q, h.svc.Today())})
}

func (h handlers) listQuotes(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	f, ok := filter(r)
	if !ok {
		invalid(w)
		return
	}
	qs, err := h.svc.ListQuotes(r.Context(), a, f)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	today := h.svc.Today()
	out := make([]QuoteJSON, 0, len(qs))
	last := ""
	for _, q := range qs {
		out = append(out, quoteJSON(q, today))
		last = q.ID
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"quotes": out, "next": nextCursor(len(qs), f.Limit, last)})
}

func (h handlers) quoteStep(step func(ctx context.Context, a authz.Actor, id string) (inv.Quote, error)) apihttp.Handler {
	return func(w http.ResponseWriter, r *http.Request, a authz.Actor) {
		id, ok := apihttp.PathID(w, r)
		if !ok {
			return
		}
		q, err := step(r.Context(), a, id)
		if err != nil {
			apihttp.WriteServiceError(w, err)
			return
		}
		apihttp.WriteJSON(w, http.StatusOK, map[string]any{"quote": quoteJSON(q, h.svc.Today())})
	}
}

func (h handlers) convertQuote(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	i, created, err := h.svc.ConvertQuote(r.Context(), a, id)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	apihttp.WriteJSON(w, status, map[string]any{"invoice": invoiceJSON(i)})
}

// --- invoices ---

func (h handlers) createInvoice(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var b invoiceBody
	if !apihttp.DecodeJSON(w, r, &b, DraftBodyBytes) {
		invalid(w)
		return
	}
	d, ok := b.draft(b.DueOn)
	if !ok {
		invalid(w)
		return
	}
	i, err := h.svc.CreateInvoice(r.Context(), a, d)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, map[string]any{"invoice": invoiceJSON(i)})
}

func (h handlers) updateInvoice(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var b invoiceBody
	if !apihttp.DecodeJSON(w, r, &b, DraftBodyBytes) {
		invalid(w)
		return
	}
	d, ok := b.draft(b.DueOn)
	if !ok {
		invalid(w)
		return
	}
	i, err := h.svc.UpdateInvoice(r.Context(), a, id, d)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"invoice": invoiceJSON(i)})
}

func (h handlers) getInvoice(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	i, err := h.svc.GetInvoice(r.Context(), a, id)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"invoice": invoiceJSON(i)})
}

func (h handlers) listInvoices(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	f, ok := filter(r)
	if !ok {
		invalid(w)
		return
	}
	is, err := h.svc.ListInvoices(r.Context(), a, f)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	out := make([]InvoiceJSON, 0, len(is))
	last := ""
	for _, i := range is {
		out = append(out, invoiceJSON(i))
		last = i.ID
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"invoices": out, "next": nextCursor(len(is), f.Limit, last)})
}

func (h handlers) invoiceStep(step func(ctx context.Context, a authz.Actor, id string) (inv.Invoice, error)) apihttp.Handler {
	return func(w http.ResponseWriter, r *http.Request, a authz.Actor) {
		id, ok := apihttp.PathID(w, r)
		if !ok {
			return
		}
		i, err := step(r.Context(), a, id)
		if err != nil {
			apihttp.WriteServiceError(w, err)
			return
		}
		apihttp.WriteJSON(w, http.StatusOK, map[string]any{"invoice": invoiceJSON(i)})
	}
}

func (h handlers) voidInvoice(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var b struct {
		Reason string `json:"reason"`
	}
	if !apihttp.DecodeJSON(w, r, &b, apihttp.DefaultBodyBytes) {
		invalid(w)
		return
	}
	i, err := h.svc.VoidInvoice(r.Context(), a, id, b.Reason)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"invoice": invoiceJSON(i)})
}

// PaymentJSON is how much of an issued invoice is paid, worked out from the
// payments ledger: unpaid, part_paid, paid, or void.
type PaymentJSON struct {
	State            string `json:"state"`
	PaidCents        int64  `json:"paid_cents"`
	OutstandingCents int64  `json:"outstanding_cents"`
	Currency         string `json:"currency"`
}

func (h handlers) invoicePayment(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	p, err := h.svc.InvoicePayment(r.Context(), a, id)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"payment": PaymentJSON{State: string(p.State),
		PaidCents: p.Paid.Cents, OutstandingCents: p.Outstanding.Cents, Currency: payments.USD}})
}
