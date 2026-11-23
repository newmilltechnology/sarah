package invoicing

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/payments"
)

// Status is where a quote or an invoice is in its life.
type Status string

// Quote states. Expired is never stored: a sent quote whose expiry date has
// passed reads as expired (see Quote.State).
const (
	QuoteDraft    Status = "draft"
	QuoteSent     Status = "sent"
	QuoteAccepted Status = "accepted"
	QuoteDeclined Status = "declined"
	QuoteExpired  Status = "expired"
)

// Invoice states. Issuing is the short step between taking a number and the
// payments charge being posted; Issue run again finishes it.
const (
	InvoiceDraft   Status = "draft"
	InvoiceIssuing Status = "issuing"
	InvoiceIssued  Status = "issued"
	InvoiceVoid    Status = "void"
)

// ChargeKind is the payments charge kind an issued invoice posts.
const ChargeKind payments.ChargeKind = "invoice"

// The owner types this module registers with documents.
const (
	OwnerInvoice = "invoicing.invoice"
	OwnerQuote   = "invoicing.quote"
)

// The numbering series.
const (
	SeriesInvoice = "invoice"
	SeriesQuote   = "quote"
)

// Limits on what a draft may hold.
const (
	MaxLines                = 100
	MaxDescription          = 200
	MaxTitle                = 200
	MaxNotes                = 2000
	MaxQuantityMilli        = 1_000_000_000 // one million units
	MaxUnitPriceCents       = 100_000_000   // USD 1,000,000.00
	MaxSourceType           = 64
	MaxSourceRef            = 128
	MaxVoidReason           = 200
	quantityScale     int64 = 1000
)

// Line is one line of a quote or an invoice. Amount is worked out by
// LineAmount and never taken from a caller.
type Line struct {
	Description   string
	QuantityMilli int64 // 1500 is 1.5
	UnitPrice     payments.Money
	Amount        payments.Money
}

// Draft is what a caller supplies to create or change a draft quote or
// invoice. Prices are the caller's: this module owns none.
type Draft struct {
	CustomerRef string // uuid, may be empty when AccountRef is set
	AccountRef  string // uuid, may be empty
	BookingRef  string // uuid, may be empty
	Title       string
	Notes       string
	// DueOn (invoices) or ExpiresOn (quotes): a calendar date, midnight
	// UTC, or zero for the business's default.
	Date       time.Time
	Lines      []Line
	SourceType string // e.g. "estimates.gfe"; stored, never looked up
	SourceRef  string
}

// Header is what quotes and invoices share.
type Header struct {
	ID          string
	TenantID    string
	Number      string // empty until sent (quote) or issued (invoice)
	Status      Status
	CustomerRef string
	AccountRef  string
	BookingRef  string
	Title       string
	Notes       string
	Lines       []Line
	Total       payments.Money
	SourceType  string
	SourceRef   string
	CreatedBy   string
	CreatedAt   time.Time
	Synthetic   bool
}

// Quote is an offer of lines at prices, for a customer to accept.
type Quote struct {
	Header
	SentOn     time.Time // date
	ExpiresOn  time.Time // date; zero until sent unless the draft named one
	AcceptedBy string
	AcceptedAt *time.Time
	DeclinedBy string
	DeclinedAt *time.Time
	InvoiceID  string // set once converted
}

// State is the quote's status as of the calendar date today: a sent quote
// past its expiry date is expired.
func (q Quote) State(today time.Time) Status {
	if q.Status == QuoteSent && !q.ExpiresOn.IsZero() && q.ExpiresOn.Before(today) {
		return QuoteExpired
	}
	return q.Status
}

// Invoice is a bill for lines at prices.
type Invoice struct {
	Header
	IssuedOn      time.Time // date
	DueOn         time.Time // date
	ChargeID      string    // the payments charge, set when issuing starts
	PDFDocumentID string
	QuoteID       string
	VoidedBy      string
	VoidedAt      *time.Time
	VoidReason    string
}

// ErrInvalid is returned by the checks below. It never carries the value.
var ErrInvalid = errors.New("invoicing: invalid value")

// FieldError names the field that failed, never its value.
type FieldError struct{ Field string }

func (e *FieldError) Error() string { return "invoicing: invalid " + e.Field }

// Unwrap lets errors.Is(err, ErrInvalid) match.
func (e *FieldError) Unwrap() error { return ErrInvalid }

func fieldErr(name string) error { return &FieldError{Field: name} }

// IsDate reports whether t is a calendar date: midnight UTC.
func IsDate(t time.Time) bool { return payments.IsDate(t) }

// DateOf returns the calendar date of t in loc, as midnight UTC.
func DateOf(t time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
}

// LineAmount is quantity × unit price, quantity in thousandths, rounded half
// away from zero. The limits on both keep the product inside an int64.
func LineAmount(quantityMilli int64, unitPrice payments.Money) (payments.Money, error) {
	if quantityMilli <= 0 || quantityMilli > MaxQuantityMilli {
		return payments.Money{}, fieldErr("quantity_milli")
	}
	if unitPrice.Currency != payments.USD || unitPrice.Cents < 0 || unitPrice.Cents > MaxUnitPriceCents {
		return payments.Money{}, fieldErr("unit_price")
	}
	p := quantityMilli * unitPrice.Cents
	cents := p / quantityScale
	if p%quantityScale*2 >= quantityScale {
		cents++
	}
	return payments.Dollars(cents), nil
}

var sourceTypeRE = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)?$`)
var sourceRefRE = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func textOK(s string, max int, required bool) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > max {
		return false
	}
	if strings.ContainsRune(s, 0) {
		return false
	}
	return !required || strings.TrimSpace(s) != ""
}

// Check validates d and returns it cleaned: text trimmed, each line's Amount
// worked out, and the total. Its error names the field, never the value.
func (d Draft) Check() (Draft, payments.Money, error) {
	if d.CustomerRef == "" && d.AccountRef == "" {
		return Draft{}, payments.Money{}, fieldErr("customer_ref")
	}
	for name, v := range map[string]string{"customer_ref": d.CustomerRef, "account_ref": d.AccountRef, "booking_ref": d.BookingRef} {
		if v != "" && !ids.IsUUID(v) {
			return Draft{}, payments.Money{}, fieldErr(name)
		}
	}
	d.Title, d.Notes = strings.TrimSpace(d.Title), strings.TrimSpace(d.Notes)
	if !textOK(d.Title, MaxTitle, false) {
		return Draft{}, payments.Money{}, fieldErr("title")
	}
	if !textOK(d.Notes, MaxNotes, false) {
		return Draft{}, payments.Money{}, fieldErr("notes")
	}
	if !d.Date.IsZero() && !IsDate(d.Date) {
		return Draft{}, payments.Money{}, fieldErr("date")
	}
	if (d.SourceType == "") != (d.SourceRef == "") {
		return Draft{}, payments.Money{}, fieldErr("source")
	}
	if d.SourceType != "" && (len(d.SourceType) > MaxSourceType || !sourceTypeRE.MatchString(d.SourceType) ||
		len(d.SourceRef) > MaxSourceRef || !sourceRefRE.MatchString(d.SourceRef)) {
		return Draft{}, payments.Money{}, fieldErr("source")
	}
	if len(d.Lines) > MaxLines {
		return Draft{}, payments.Money{}, fieldErr("lines")
	}
	total := payments.Dollars(0)
	lines := make([]Line, len(d.Lines))
	for i, l := range d.Lines {
		l.Description = strings.TrimSpace(l.Description)
		if !textOK(l.Description, MaxDescription, true) {
			return Draft{}, payments.Money{}, fieldErr("lines.description")
		}
		amt, err := LineAmount(l.QuantityMilli, l.UnitPrice)
		if err != nil {
			return Draft{}, payments.Money{}, fieldErr("lines." + err.(*FieldError).Field)
		}
		l.Amount = amt
		if total, err = total.Add(amt); err != nil {
			return Draft{}, payments.Money{}, fieldErr("lines")
		}
		lines[i] = l
	}
	d.Lines = lines
	return d, total, nil
}

// CheckVoidReason validates a void reason and returns it trimmed.
func CheckVoidReason(r string) (string, error) {
	r = strings.TrimSpace(r)
	if !textOK(r, MaxVoidReason, true) {
		return "", fieldErr("reason")
	}
	return r, nil
}

// FormatNumber is a series prefix and a counter value: "INV-" and 7 give
// "INV-000007".
func FormatNumber(prefix string, n int64) string { return fmt.Sprintf("%s%06d", prefix, n) }

var prefixRE = regexp.MustCompile(`^[A-Za-z0-9-]{0,12}$`)

// ValidPrefix reports whether p may lead a number.
func ValidPrefix(p string) bool { return prefixRE.MatchString(p) }
