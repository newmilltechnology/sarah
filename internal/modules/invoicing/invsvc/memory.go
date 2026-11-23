package invsvc

import (
	"context"
	"sort"
	"sync"
	"time"

	inv "newmill-platform/internal/modules/invoicing"
)

// MemoryStore is a Store in memory, for tests. It copies values in and out,
// so a caller cannot change what it holds.
type MemoryStore struct {
	mu       sync.Mutex
	quotes   map[string]inv.Quote
	invoices map[string]inv.Invoice
	counters map[string]int64 // tenant + "/" + series
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{quotes: map[string]inv.Quote{}, invoices: map[string]inv.Invoice{},
		counters: map[string]int64{}}
}

func copyLines(l []inv.Line) []inv.Line { return append([]inv.Line(nil), l...) }

func (m *MemoryStore) next(tenantID, series string) int64 {
	m.counters[tenantID+"/"+series]++
	return m.counters[tenantID+"/"+series]
}

// InsertQuote implements Store.
func (m *MemoryStore) InsertQuote(ctx context.Context, q inv.Quote) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	q.Lines = copyLines(q.Lines)
	m.quotes[q.ID] = q
	return nil
}

func (m *MemoryStore) quote(tenantID, id string) (inv.Quote, error) {
	q, ok := m.quotes[id]
	if !ok || q.TenantID != tenantID {
		return inv.Quote{}, ErrMissing
	}
	q.Lines = copyLines(q.Lines)
	return q, nil
}

// GetQuote implements Store.
func (m *MemoryStore) GetQuote(ctx context.Context, tenantID, id string) (inv.Quote, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.quote(tenantID, id)
}

// UpdateQuoteDraft implements Store.
func (m *MemoryStore) UpdateQuoteDraft(ctx context.Context, q inv.Quote) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, err := m.quote(q.TenantID, q.ID)
	if err != nil {
		return err
	}
	if old.Status != inv.QuoteDraft {
		return ErrState
	}
	old.CustomerRef, old.AccountRef, old.BookingRef = q.CustomerRef, q.AccountRef, q.BookingRef
	old.Title, old.Notes, old.Lines, old.Total = q.Title, q.Notes, copyLines(q.Lines), q.Total
	old.SourceType, old.SourceRef, old.ExpiresOn = q.SourceType, q.SourceRef, q.ExpiresOn
	m.quotes[q.ID] = old
	return nil
}

// SendQuote implements Store.
func (m *MemoryStore) SendQuote(ctx context.Context, tenantID, id, prefix string, sentOn, expiresOn time.Time) (inv.Quote, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q, err := m.quote(tenantID, id)
	if err != nil {
		return inv.Quote{}, err
	}
	if q.Status != inv.QuoteDraft {
		return inv.Quote{}, ErrState
	}
	q.Number = inv.FormatNumber(prefix, m.next(tenantID, inv.SeriesQuote))
	q.Status, q.SentOn = inv.QuoteSent, sentOn
	if q.ExpiresOn.IsZero() {
		q.ExpiresOn = expiresOn
	}
	m.quotes[id] = q
	return q, nil
}

// DecideQuote implements Store.
func (m *MemoryStore) DecideQuote(ctx context.Context, tenantID, id string, accept bool, by string, at, today time.Time) (inv.Quote, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q, err := m.quote(tenantID, id)
	if err != nil {
		return inv.Quote{}, err
	}
	if q.State(today) != inv.QuoteSent {
		return inv.Quote{}, ErrState
	}
	if accept {
		q.Status, q.AcceptedBy, q.AcceptedAt = inv.QuoteAccepted, by, &at
	} else {
		q.Status, q.DeclinedBy, q.DeclinedAt = inv.QuoteDeclined, by, &at
	}
	m.quotes[id] = q
	return q, nil
}

// ConvertQuote implements Store.
func (m *MemoryStore) ConvertQuote(ctx context.Context, tenantID, quoteID string, draft inv.Invoice) (inv.Invoice, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q, err := m.quote(tenantID, quoteID)
	if err != nil {
		return inv.Invoice{}, false, err
	}
	if q.Status != inv.QuoteAccepted {
		return inv.Invoice{}, false, ErrState
	}
	if q.InvoiceID != "" {
		i, err := m.invoice(tenantID, q.InvoiceID)
		return i, false, err
	}
	draft.Lines = copyLines(draft.Lines)
	m.invoices[draft.ID] = draft
	q.InvoiceID = draft.ID
	m.quotes[quoteID] = q
	return draft, true, nil
}

func matches(h inv.Header, f Filter) bool {
	return (f.CustomerRef == "" || h.CustomerRef == f.CustomerRef) &&
		(f.AccountRef == "" || h.AccountRef == f.AccountRef) &&
		(f.Status == "" || h.Status == f.Status)
}

// pageKey is what a list sorts on: newest first by created_at, then by id,
// as the PostgreSQL store's ORDER BY created_at DESC, id DESC.
type pageKey struct {
	at time.Time
	id string
}

func (k pageKey) before(o pageKey) bool {
	if !k.at.Equal(o.at) {
		return k.at.After(o.at)
	}
	return k.id > o.id
}

// page orders keys newest first and cuts the page after the cursor. An
// unknown cursor gives an empty page, as in the PostgreSQL store.
func page(keys []pageKey, f Filter) []string {
	sort.Slice(keys, func(i, j int) bool { return keys[i].before(keys[j]) })
	if f.Cursor != "" {
		at := -1
		for n, k := range keys {
			if k.id == f.Cursor {
				at = n
				break
			}
		}
		if at < 0 {
			return nil
		}
		keys = keys[at+1:]
	}
	if f.Limit > 0 && len(keys) > f.Limit {
		keys = keys[:f.Limit]
	}
	ids := make([]string, len(keys))
	for n, k := range keys {
		ids[n] = k.id
	}
	return ids
}

// ListQuotes implements Store.
func (m *MemoryStore) ListQuotes(ctx context.Context, tenantID string, f Filter) ([]inv.Quote, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var keys []pageKey
	for id, q := range m.quotes {
		if q.TenantID == tenantID && (matches(q.Header, f) || id == f.Cursor) {
			keys = append(keys, pageKey{q.CreatedAt, id})
		}
	}
	var out []inv.Quote
	for _, id := range page(keys, f) {
		q, _ := m.quote(tenantID, id)
		out = append(out, q)
	}
	return out, nil
}

// InsertInvoice implements Store.
func (m *MemoryStore) InsertInvoice(ctx context.Context, i inv.Invoice) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i.Lines = copyLines(i.Lines)
	m.invoices[i.ID] = i
	return nil
}

func (m *MemoryStore) invoice(tenantID, id string) (inv.Invoice, error) {
	i, ok := m.invoices[id]
	if !ok || i.TenantID != tenantID {
		return inv.Invoice{}, ErrMissing
	}
	i.Lines = copyLines(i.Lines)
	return i, nil
}

// GetInvoice implements Store.
func (m *MemoryStore) GetInvoice(ctx context.Context, tenantID, id string) (inv.Invoice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.invoice(tenantID, id)
}

// UpdateInvoiceDraft implements Store.
func (m *MemoryStore) UpdateInvoiceDraft(ctx context.Context, i inv.Invoice) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, err := m.invoice(i.TenantID, i.ID)
	if err != nil {
		return err
	}
	if old.Status != inv.InvoiceDraft {
		return ErrState
	}
	old.CustomerRef, old.AccountRef, old.BookingRef = i.CustomerRef, i.AccountRef, i.BookingRef
	old.Title, old.Notes, old.Lines, old.Total = i.Title, i.Notes, copyLines(i.Lines), i.Total
	old.SourceType, old.SourceRef, old.DueOn = i.SourceType, i.SourceRef, i.DueOn
	m.invoices[i.ID] = old
	return nil
}

// BeginIssue implements Store.
func (m *MemoryStore) BeginIssue(ctx context.Context, tenantID, id, prefix string, issuedOn, dueOn time.Time, chargeID string) (inv.Invoice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i, err := m.invoice(tenantID, id)
	if err != nil {
		return inv.Invoice{}, err
	}
	switch i.Status {
	case inv.InvoiceIssuing, inv.InvoiceIssued:
		return i, nil
	case inv.InvoiceDraft:
	default:
		return inv.Invoice{}, ErrState
	}
	i.Number = inv.FormatNumber(prefix, m.next(tenantID, inv.SeriesInvoice))
	i.Status, i.IssuedOn, i.ChargeID = inv.InvoiceIssuing, issuedOn, chargeID
	if i.DueOn.IsZero() {
		i.DueOn = dueOn
	}
	m.invoices[id] = i
	return i, nil
}

// FinishIssue implements Store.
func (m *MemoryStore) FinishIssue(ctx context.Context, tenantID, id string) (inv.Invoice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i, err := m.invoice(tenantID, id)
	if err != nil {
		return inv.Invoice{}, err
	}
	switch i.Status {
	case inv.InvoiceIssued:
		return i, nil
	case inv.InvoiceIssuing:
	default:
		return inv.Invoice{}, ErrState
	}
	i.Status = inv.InvoiceIssued
	m.invoices[id] = i
	return i, nil
}

// SetPDF implements Store.
func (m *MemoryStore) SetPDF(ctx context.Context, tenantID, id, documentID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i, err := m.invoice(tenantID, id)
	if err != nil {
		return err
	}
	if i.Status != inv.InvoiceIssued {
		return ErrState
	}
	i.PDFDocumentID = documentID
	m.invoices[id] = i
	return nil
}

// VoidInvoice implements Store.
func (m *MemoryStore) VoidInvoice(ctx context.Context, tenantID, id, by, reason string, at time.Time) (inv.Invoice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i, err := m.invoice(tenantID, id)
	if err != nil {
		return inv.Invoice{}, err
	}
	if i.Status != inv.InvoiceIssued {
		return inv.Invoice{}, ErrState
	}
	i.Status, i.VoidedBy, i.VoidedAt, i.VoidReason = inv.InvoiceVoid, by, &at, reason
	m.invoices[id] = i
	return i, nil
}

// ListInvoices implements Store.
func (m *MemoryStore) ListInvoices(ctx context.Context, tenantID string, f Filter) ([]inv.Invoice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var keys []pageKey
	for id, i := range m.invoices {
		if i.TenantID == tenantID && (matches(i.Header, f) || id == f.Cursor) {
			keys = append(keys, pageKey{i.CreatedAt, id})
		}
	}
	var out []inv.Invoice
	for _, id := range page(keys, f) {
		i, _ := m.invoice(tenantID, id)
		out = append(out, i)
	}
	return out, nil
}
