// Package invpg implements invsvc.Store on PostgreSQL over the invoicing
// module's tables (migration 16001).
//
// Every operation runs inside tenancy.WithTenant, so row level security
// scopes the transaction to the tenant, and every value is bound as a
// parameter. Numbers come from invoicing_counters, locked in the same
// transaction as the record they number, so they have no gaps. Database
// errors come back as a fixed message with at most the SQLSTATE code. Nothing
// here deletes a quote or an invoice.
package invpg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/ids"
	inv "newmill-platform/internal/modules/invoicing"
	"newmill-platform/internal/modules/invoicing/invsvc"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/tenancy"
)

// ErrMissingPool is returned by New for a nil pool.
var ErrMissingPool = errors.New("invpg: missing pool")

// ErrInvalid is returned for a value refused before the database.
var ErrInvalid = errors.New("invpg: invalid value")

// Store is an invsvc.Store on PostgreSQL.
type Store struct{ pool tenancy.Pool }

var _ invsvc.Store = (*Store)(nil)

// New returns a Store over pool.
func New(pool tenancy.Pool) (*Store, error) {
	if pool == nil {
		return nil, ErrMissingPool
	}
	return &Store{pool: pool}, nil
}

type dbErr struct{ operation, code string }

func (e dbErr) Error() string {
	if e.code == "" {
		return "invpg: " + e.operation
	}
	return fmt.Sprintf("invpg: %s (SQLSTATE %s)", e.operation, e.code)
}

const checkViolation = "23514"

func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

func final(operation string, err error) error {
	if err == nil {
		return nil
	}
	for _, keep := range []error{tenancy.ErrInvalidTenantID, ErrInvalid, invsvc.ErrMissing, invsvc.ErrState} {
		if errors.Is(err, keep) {
			return err
		}
	}
	if sqlState(err) == checkViolation {
		// The guards' refusals: a change the status does not allow.
		return invsvc.ErrState
	}
	if _, ok := err.(dbErr); ok {
		return err
	}
	return dbErr{operation: operation, code: sqlState(err)}
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func date(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

func uuidsOK(vals ...string) bool {
	for _, v := range vals {
		if !ids.IsUUID(v) {
			return false
		}
	}
	return true
}

func optionalUUIDsOK(vals ...string) bool {
	for _, v := range vals {
		if v != "" && !ids.IsUUID(v) {
			return false
		}
	}
	return true
}

func headerOK(h inv.Header) bool {
	return uuidsOK(h.ID, h.TenantID) && optionalUUIDsOK(h.CustomerRef, h.AccountRef, h.BookingRef, h.CreatedBy) &&
		h.Total.Currency == payments.USD && len(h.Lines) <= inv.MaxLines
}

// next takes the next number of a series, locking the counter row for the
// rest of the transaction.
func next(ctx context.Context, tx pgx.Tx, tenantID, series string) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `INSERT INTO invoicing_counters (tenant_id, series, last) VALUES ($1::uuid, $2, 1)
		ON CONFLICT (tenant_id, series) DO UPDATE SET last = invoicing_counters.last + 1
		RETURNING last`, tenantID, series).Scan(&n)
	return n, err
}

// replaceLines writes a draft's lines; the guard refuses it once the
// parent is not a draft.
func replaceLines(ctx context.Context, tx pgx.Tx, table, parentCol, parentID, tenantID string, lines []inv.Line, synthetic bool) error {
	if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE `+parentCol+` = $1::uuid`, parentID); err != nil {
		return err
	}
	for n, l := range lines {
		if l.UnitPrice.Currency != payments.USD || l.Amount.Currency != payments.USD {
			return ErrInvalid
		}
		if _, err := tx.Exec(ctx, `INSERT INTO `+table+` (`+parentCol+`, tenant_id, position, description, quantity_milli,
			unit_price_cents, amount_cents, synthetic) VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8)`,
			parentID, tenantID, n, l.Description, l.QuantityMilli, l.UnitPrice.Cents, l.Amount.Cents, synthetic); err != nil {
			return err
		}
	}
	return nil
}

// loadLines reads the lines of the given parents, in order.
func loadLines(ctx context.Context, tx pgx.Tx, table, parentCol string, parents []string) (map[string][]inv.Line, error) {
	out := map[string][]inv.Line{}
	if len(parents) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT `+parentCol+`::text, description, quantity_milli, unit_price_cents, amount_cents
		FROM `+table+` WHERE `+parentCol+` = ANY($1::uuid[]) ORDER BY `+parentCol+`, position`, parents)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		var l inv.Line
		var price, amount int64
		if err := rows.Scan(&p, &l.Description, &l.QuantityMilli, &price, &amount); err != nil {
			return nil, err
		}
		l.UnitPrice, l.Amount = payments.Dollars(price), payments.Dollars(amount)
		out[p] = append(out[p], l)
	}
	return out, rows.Err()
}

type scanner interface{ Scan(dest ...any) error }

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func day(p *time.Time) time.Time {
	if p == nil {
		return time.Time{}
	}
	return time.Date(p.Year(), p.Month(), p.Day(), 0, 0, 0, 0, time.UTC)
}

func stamp(p *time.Time) *time.Time {
	if p == nil {
		return nil
	}
	t := p.UTC()
	return &t
}

const headerCols = `id::text, tenant_id::text, number, status, customer_ref::text, account_ref::text, booking_ref::text,
	title, notes, total_cents, currency, source_type, source_ref, created_by::text, created_at, synthetic`

func scanHeader(row []any, h *inv.Header, number, customer, account, booking, srcType, srcRef, createdBy **string, total *int64) []any {
	return append([]any{&h.ID, &h.TenantID, number, &h.Status, customer, account, booking, &h.Title, &h.Notes, total,
		&h.Total.Currency, srcType, srcRef, createdBy, &h.CreatedAt, &h.Synthetic}, row...)
}

func fillHeader(h *inv.Header, number, customer, account, booking, srcType, srcRef, createdBy *string, total int64) {
	h.Number, h.CustomerRef, h.AccountRef, h.BookingRef = str(number), str(customer), str(account), str(booking)
	h.SourceType, h.SourceRef, h.CreatedBy = str(srcType), str(srcRef), str(createdBy)
	h.Total.Cents = total
	h.CreatedAt = h.CreatedAt.UTC()
}

// --- quotes ---

const quoteCols = headerCols + `, sent_on, expires_on, accepted_by::text, accepted_at, declined_by::text, declined_at, invoice_id::text`

func scanQuote(r scanner) (inv.Quote, error) {
	var q inv.Quote
	var number, customer, account, booking, srcType, srcRef, createdBy, acceptedBy, declinedBy, invoiceID *string
	var total int64
	var sentOn, expiresOn, acceptedAt, declinedAt *time.Time
	dest := scanHeader([]any{&sentOn, &expiresOn, &acceptedBy, &acceptedAt, &declinedBy, &declinedAt, &invoiceID},
		&q.Header, &number, &customer, &account, &booking, &srcType, &srcRef, &createdBy, &total)
	if err := r.Scan(dest...); err != nil {
		return inv.Quote{}, err
	}
	fillHeader(&q.Header, number, customer, account, booking, srcType, srcRef, createdBy, total)
	q.SentOn, q.ExpiresOn = day(sentOn), day(expiresOn)
	q.AcceptedBy, q.AcceptedAt, q.DeclinedBy, q.DeclinedAt = str(acceptedBy), stamp(acceptedAt), str(declinedBy), stamp(declinedAt)
	q.InvoiceID = str(invoiceID)
	return q, nil
}

func getQuote(ctx context.Context, tx pgx.Tx, tenantID, id string, lock bool) (inv.Quote, error) {
	sql := `SELECT ` + quoteCols + ` FROM quotes WHERE id = $1::uuid AND tenant_id = $2::uuid`
	if lock {
		sql += ` FOR UPDATE`
	}
	q, err := scanQuote(tx.QueryRow(ctx, sql, id, tenantID))
	if errors.Is(err, pgx.ErrNoRows) {
		return inv.Quote{}, invsvc.ErrMissing
	}
	if err != nil {
		return inv.Quote{}, err
	}
	lines, err := loadLines(ctx, tx, "quote_lines", "quote_id", []string{id})
	q.Lines = lines[id]
	return q, err
}

// InsertQuote implements invsvc.Store.
func (s *Store) InsertQuote(ctx context.Context, q inv.Quote) error {
	if !headerOK(q.Header) || q.Status != inv.QuoteDraft {
		return ErrInvalid
	}
	err := tenancy.WithTenant(ctx, s.pool, q.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO quotes (id, tenant_id, status, customer_ref, account_ref, booking_ref, title, notes,
			total_cents, currency, source_type, source_ref, expires_on, created_by, created_at, synthetic)
			VALUES ($1::uuid, $2::uuid, 'draft', $3::uuid, $4::uuid, $5::uuid, $6, $7, $8, $9, $10, $11, $12::date, $13::uuid, $14, $15)`,
			q.ID, q.TenantID, nullable(q.CustomerRef), nullable(q.AccountRef), nullable(q.BookingRef), q.Title, q.Notes,
			q.Total.Cents, q.Total.Currency, nullable(q.SourceType), nullable(q.SourceRef), date(q.ExpiresOn),
			nullable(q.CreatedBy), q.CreatedAt.UTC(), q.Synthetic); err != nil {
			return err
		}
		return replaceLines(ctx, tx, "quote_lines", "quote_id", q.ID, q.TenantID, q.Lines, q.Synthetic)
	})
	return final("insert quote", err)
}

// GetQuote implements invsvc.Store.
func (s *Store) GetQuote(ctx context.Context, tenantID, id string) (inv.Quote, error) {
	if !uuidsOK(tenantID, id) {
		return inv.Quote{}, invsvc.ErrMissing
	}
	var q inv.Quote
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		q, err = getQuote(ctx, tx, tenantID, id, false)
		return err
	})
	return q, final("get quote", err)
}

// UpdateQuoteDraft implements invsvc.Store.
func (s *Store) UpdateQuoteDraft(ctx context.Context, q inv.Quote) error {
	if !headerOK(q.Header) {
		return ErrInvalid
	}
	err := tenancy.WithTenant(ctx, s.pool, q.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		old, err := getQuote(ctx, tx, q.TenantID, q.ID, true)
		if err != nil {
			return err
		}
		if old.Status != inv.QuoteDraft {
			return invsvc.ErrState
		}
		if _, err := tx.Exec(ctx, `UPDATE quotes SET customer_ref = $3::uuid, account_ref = $4::uuid, booking_ref = $5::uuid,
			title = $6, notes = $7, total_cents = $8, source_type = $9, source_ref = $10, expires_on = $11::date
			WHERE id = $1::uuid AND tenant_id = $2::uuid`,
			q.ID, q.TenantID, nullable(q.CustomerRef), nullable(q.AccountRef), nullable(q.BookingRef), q.Title, q.Notes,
			q.Total.Cents, nullable(q.SourceType), nullable(q.SourceRef), date(q.ExpiresOn)); err != nil {
			return err
		}
		return replaceLines(ctx, tx, "quote_lines", "quote_id", q.ID, q.TenantID, q.Lines, old.Synthetic)
	})
	return final("update quote", err)
}

// SendQuote implements invsvc.Store.
func (s *Store) SendQuote(ctx context.Context, tenantID, id, prefix string, sentOn, expiresOn time.Time) (inv.Quote, error) {
	if !uuidsOK(tenantID, id) || !inv.ValidPrefix(prefix) || !inv.IsDate(sentOn) || !inv.IsDate(expiresOn) {
		return inv.Quote{}, ErrInvalid
	}
	var q inv.Quote
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		old, err := getQuote(ctx, tx, tenantID, id, true)
		if err != nil {
			return err
		}
		if old.Status != inv.QuoteDraft {
			return invsvc.ErrState
		}
		n, err := next(ctx, tx, tenantID, inv.SeriesQuote)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE quotes SET status = 'sent', number = $3, sent_on = $4::date,
			expires_on = COALESCE(expires_on, $5::date) WHERE id = $1::uuid AND tenant_id = $2::uuid`,
			id, tenantID, inv.FormatNumber(prefix, n), sentOn, expiresOn); err != nil {
			return err
		}
		q, err = getQuote(ctx, tx, tenantID, id, false)
		return err
	})
	return q, final("send quote", err)
}

// DecideQuote implements invsvc.Store.
func (s *Store) DecideQuote(ctx context.Context, tenantID, id string, accept bool, by string, at, today time.Time) (inv.Quote, error) {
	if !uuidsOK(tenantID, id, by) || at.IsZero() || !inv.IsDate(today) {
		return inv.Quote{}, ErrInvalid
	}
	var q inv.Quote
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		old, err := getQuote(ctx, tx, tenantID, id, true)
		if err != nil {
			return err
		}
		if old.State(today) != inv.QuoteSent {
			return invsvc.ErrState
		}
		sql := `UPDATE quotes SET status = 'declined', declined_by = $3::uuid, declined_at = $4 WHERE id = $1::uuid AND tenant_id = $2::uuid`
		if accept {
			sql = `UPDATE quotes SET status = 'accepted', accepted_by = $3::uuid, accepted_at = $4 WHERE id = $1::uuid AND tenant_id = $2::uuid`
		}
		if _, err := tx.Exec(ctx, sql, id, tenantID, by, at.UTC()); err != nil {
			return err
		}
		q, err = getQuote(ctx, tx, tenantID, id, false)
		return err
	})
	return q, final("decide quote", err)
}

// ConvertQuote implements invsvc.Store.
func (s *Store) ConvertQuote(ctx context.Context, tenantID, quoteID string, draft inv.Invoice) (inv.Invoice, bool, error) {
	if !uuidsOK(tenantID, quoteID) || draft.TenantID != tenantID || draft.QuoteID != quoteID || !headerOK(draft.Header) {
		return inv.Invoice{}, false, ErrInvalid
	}
	var out inv.Invoice
	var created bool
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		q, err := getQuote(ctx, tx, tenantID, quoteID, true)
		if err != nil {
			return err
		}
		if q.Status != inv.QuoteAccepted {
			return invsvc.ErrState
		}
		if q.InvoiceID != "" {
			out, err = getInvoice(ctx, tx, tenantID, q.InvoiceID, false)
			return err
		}
		if err := insertInvoice(ctx, tx, draft); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE quotes SET invoice_id = $3::uuid WHERE id = $1::uuid AND tenant_id = $2::uuid`,
			quoteID, tenantID, draft.ID); err != nil {
			return err
		}
		created = true
		out, err = getInvoice(ctx, tx, tenantID, draft.ID, false)
		return err
	})
	return out, created, final("convert quote", err)
}

// listWhere builds the shared filter of a list.
func listWhere(table string, tenantID string, f invsvc.Filter) (string, []any) {
	where := `tenant_id = $1::uuid`
	args := []any{tenantID}
	add := func(cond string, v any) {
		args = append(args, v)
		where += fmt.Sprintf(" AND "+cond, len(args))
	}
	if f.CustomerRef != "" {
		add("customer_ref = $%d::uuid", f.CustomerRef)
	}
	if f.AccountRef != "" {
		add("account_ref = $%d::uuid", f.AccountRef)
	}
	if f.Status != "" {
		add("status = $%d", string(f.Status))
	}
	if f.Cursor != "" {
		add("(created_at, id) < (SELECT created_at, id FROM "+table+" WHERE id = $%d::uuid)", f.Cursor)
	}
	limit := f.Limit
	if limit <= 0 || limit > invsvc.MaxPage {
		limit = invsvc.MaxPage
	}
	return where + fmt.Sprintf(" ORDER BY created_at DESC, id DESC LIMIT %d", limit), args
}

func filterOK(tenantID string, f invsvc.Filter) bool {
	return ids.IsUUID(tenantID) && optionalUUIDsOK(f.CustomerRef, f.AccountRef, f.Cursor)
}

// ListQuotes implements invsvc.Store.
func (s *Store) ListQuotes(ctx context.Context, tenantID string, f invsvc.Filter) ([]inv.Quote, error) {
	if !filterOK(tenantID, f) {
		return nil, ErrInvalid
	}
	var out []inv.Quote
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		where, args := listWhere("quotes", tenantID, f)
		rows, err := tx.Query(ctx, `SELECT `+quoteCols+` FROM quotes WHERE `+where, args...)
		if err != nil {
			return err
		}
		var keys []string
		for rows.Next() {
			q, err := scanQuote(rows)
			if err != nil {
				rows.Close()
				return err
			}
			out = append(out, q)
			keys = append(keys, q.ID)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		lines, err := loadLines(ctx, tx, "quote_lines", "quote_id", keys)
		for n := range out {
			out[n].Lines = lines[out[n].ID]
		}
		return err
	})
	return out, final("list quotes", err)
}

// --- invoices ---

const invoiceCols = headerCols + `, quote_id::text, issued_on, due_on, charge_id::text, pdf_document_id::text,
	voided_by::text, voided_at, void_reason`

func scanInvoice(r scanner) (inv.Invoice, error) {
	var i inv.Invoice
	var number, customer, account, booking, srcType, srcRef, createdBy, quoteID, chargeID, pdfID, voidedBy, reason *string
	var total int64
	var issuedOn, dueOn, voidedAt *time.Time
	dest := scanHeader([]any{&quoteID, &issuedOn, &dueOn, &chargeID, &pdfID, &voidedBy, &voidedAt, &reason},
		&i.Header, &number, &customer, &account, &booking, &srcType, &srcRef, &createdBy, &total)
	if err := r.Scan(dest...); err != nil {
		return inv.Invoice{}, err
	}
	fillHeader(&i.Header, number, customer, account, booking, srcType, srcRef, createdBy, total)
	i.QuoteID, i.IssuedOn, i.DueOn, i.ChargeID, i.PDFDocumentID = str(quoteID), day(issuedOn), day(dueOn), str(chargeID), str(pdfID)
	i.VoidedBy, i.VoidedAt, i.VoidReason = str(voidedBy), stamp(voidedAt), str(reason)
	return i, nil
}

func getInvoice(ctx context.Context, tx pgx.Tx, tenantID, id string, lock bool) (inv.Invoice, error) {
	sql := `SELECT ` + invoiceCols + ` FROM invoices WHERE id = $1::uuid AND tenant_id = $2::uuid`
	if lock {
		sql += ` FOR UPDATE`
	}
	i, err := scanInvoice(tx.QueryRow(ctx, sql, id, tenantID))
	if errors.Is(err, pgx.ErrNoRows) {
		return inv.Invoice{}, invsvc.ErrMissing
	}
	if err != nil {
		return inv.Invoice{}, err
	}
	lines, err := loadLines(ctx, tx, "invoice_lines", "invoice_id", []string{id})
	i.Lines = lines[id]
	return i, err
}

func insertInvoice(ctx context.Context, tx pgx.Tx, i inv.Invoice) error {
	if _, err := tx.Exec(ctx, `INSERT INTO invoices (id, tenant_id, status, customer_ref, account_ref, booking_ref, title, notes,
		total_cents, currency, source_type, source_ref, quote_id, due_on, created_by, created_at, synthetic)
		VALUES ($1::uuid, $2::uuid, 'draft', $3::uuid, $4::uuid, $5::uuid, $6, $7, $8, $9, $10, $11, $12::uuid, $13::date, $14::uuid, $15, $16)`,
		i.ID, i.TenantID, nullable(i.CustomerRef), nullable(i.AccountRef), nullable(i.BookingRef), i.Title, i.Notes,
		i.Total.Cents, i.Total.Currency, nullable(i.SourceType), nullable(i.SourceRef), nullable(i.QuoteID), date(i.DueOn),
		nullable(i.CreatedBy), i.CreatedAt.UTC(), i.Synthetic); err != nil {
		return err
	}
	return replaceLines(ctx, tx, "invoice_lines", "invoice_id", i.ID, i.TenantID, i.Lines, i.Synthetic)
}

// InsertInvoice implements invsvc.Store.
func (s *Store) InsertInvoice(ctx context.Context, i inv.Invoice) error {
	if !headerOK(i.Header) || i.Status != inv.InvoiceDraft || !optionalUUIDsOK(i.QuoteID) {
		return ErrInvalid
	}
	err := tenancy.WithTenant(ctx, s.pool, i.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		return insertInvoice(ctx, tx, i)
	})
	return final("insert invoice", err)
}

// GetInvoice implements invsvc.Store.
func (s *Store) GetInvoice(ctx context.Context, tenantID, id string) (inv.Invoice, error) {
	if !uuidsOK(tenantID, id) {
		return inv.Invoice{}, invsvc.ErrMissing
	}
	var i inv.Invoice
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		i, err = getInvoice(ctx, tx, tenantID, id, false)
		return err
	})
	return i, final("get invoice", err)
}

// UpdateInvoiceDraft implements invsvc.Store.
func (s *Store) UpdateInvoiceDraft(ctx context.Context, i inv.Invoice) error {
	if !headerOK(i.Header) {
		return ErrInvalid
	}
	err := tenancy.WithTenant(ctx, s.pool, i.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		old, err := getInvoice(ctx, tx, i.TenantID, i.ID, true)
		if err != nil {
			return err
		}
		if old.Status != inv.InvoiceDraft {
			return invsvc.ErrState
		}
		if _, err := tx.Exec(ctx, `UPDATE invoices SET customer_ref = $3::uuid, account_ref = $4::uuid, booking_ref = $5::uuid,
			title = $6, notes = $7, total_cents = $8, source_type = $9, source_ref = $10, due_on = $11::date
			WHERE id = $1::uuid AND tenant_id = $2::uuid`,
			i.ID, i.TenantID, nullable(i.CustomerRef), nullable(i.AccountRef), nullable(i.BookingRef), i.Title, i.Notes,
			i.Total.Cents, nullable(i.SourceType), nullable(i.SourceRef), date(i.DueOn)); err != nil {
			return err
		}
		return replaceLines(ctx, tx, "invoice_lines", "invoice_id", i.ID, i.TenantID, i.Lines, old.Synthetic)
	})
	return final("update invoice", err)
}

// BeginIssue implements invsvc.Store.
func (s *Store) BeginIssue(ctx context.Context, tenantID, id, prefix string, issuedOn, dueOn time.Time, chargeID string) (inv.Invoice, error) {
	if !uuidsOK(tenantID, id, chargeID) || !inv.ValidPrefix(prefix) || !inv.IsDate(issuedOn) || !inv.IsDate(dueOn) {
		return inv.Invoice{}, ErrInvalid
	}
	var out inv.Invoice
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		old, err := getInvoice(ctx, tx, tenantID, id, true)
		if err != nil {
			return err
		}
		switch old.Status {
		case inv.InvoiceIssuing, inv.InvoiceIssued:
			out = old
			return nil
		case inv.InvoiceDraft:
		default:
			return invsvc.ErrState
		}
		n, err := next(ctx, tx, tenantID, inv.SeriesInvoice)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE invoices SET status = 'issuing', number = $3, issued_on = $4::date,
			due_on = COALESCE(due_on, $5::date), charge_id = $6::uuid WHERE id = $1::uuid AND tenant_id = $2::uuid`,
			id, tenantID, inv.FormatNumber(prefix, n), issuedOn, dueOn, chargeID); err != nil {
			return err
		}
		out, err = getInvoice(ctx, tx, tenantID, id, false)
		return err
	})
	return out, final("begin issue", err)
}

// FinishIssue implements invsvc.Store.
func (s *Store) FinishIssue(ctx context.Context, tenantID, id string) (inv.Invoice, error) {
	if !uuidsOK(tenantID, id) {
		return inv.Invoice{}, ErrInvalid
	}
	var out inv.Invoice
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		old, err := getInvoice(ctx, tx, tenantID, id, true)
		if err != nil {
			return err
		}
		switch old.Status {
		case inv.InvoiceIssued:
			out = old
			return nil
		case inv.InvoiceIssuing:
		default:
			return invsvc.ErrState
		}
		if _, err := tx.Exec(ctx, `UPDATE invoices SET status = 'issued' WHERE id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID); err != nil {
			return err
		}
		out, err = getInvoice(ctx, tx, tenantID, id, false)
		return err
	})
	return out, final("finish issue", err)
}

// SetPDF implements invsvc.Store.
func (s *Store) SetPDF(ctx context.Context, tenantID, id, documentID string) error {
	if !uuidsOK(tenantID, id, documentID) {
		return ErrInvalid
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE invoices SET pdf_document_id = $3::uuid
			WHERE id = $1::uuid AND tenant_id = $2::uuid AND status = 'issued'`, id, tenantID, documentID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			if _, err := getInvoice(ctx, tx, tenantID, id, false); err != nil {
				return err
			}
			return invsvc.ErrState
		}
		return nil
	})
	return final("set pdf", err)
}

// VoidInvoice implements invsvc.Store.
func (s *Store) VoidInvoice(ctx context.Context, tenantID, id, by, reason string, at time.Time) (inv.Invoice, error) {
	if !uuidsOK(tenantID, id, by) || at.IsZero() {
		return inv.Invoice{}, ErrInvalid
	}
	if _, err := inv.CheckVoidReason(reason); err != nil {
		return inv.Invoice{}, ErrInvalid
	}
	var out inv.Invoice
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		old, err := getInvoice(ctx, tx, tenantID, id, true)
		if err != nil {
			return err
		}
		if old.Status != inv.InvoiceIssued {
			return invsvc.ErrState
		}
		if _, err := tx.Exec(ctx, `UPDATE invoices SET status = 'void', voided_by = $3::uuid, voided_at = $4, void_reason = $5
			WHERE id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID, by, at.UTC(), reason); err != nil {
			return err
		}
		out, err = getInvoice(ctx, tx, tenantID, id, false)
		return err
	})
	return out, final("void invoice", err)
}

// ListInvoices implements invsvc.Store.
func (s *Store) ListInvoices(ctx context.Context, tenantID string, f invsvc.Filter) ([]inv.Invoice, error) {
	if !filterOK(tenantID, f) {
		return nil, ErrInvalid
	}
	var out []inv.Invoice
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		where, args := listWhere("invoices", tenantID, f)
		rows, err := tx.Query(ctx, `SELECT `+invoiceCols+` FROM invoices WHERE `+where, args...)
		if err != nil {
			return err
		}
		var keys []string
		for rows.Next() {
			i, err := scanInvoice(rows)
			if err != nil {
				rows.Close()
				return err
			}
			out = append(out, i)
			keys = append(keys, i.ID)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		lines, err := loadLines(ctx, tx, "invoice_lines", "invoice_id", keys)
		for n := range out {
			out[n].Lines = lines[out[n].ID]
		}
		return err
	})
	return out, final("list invoices", err)
}
