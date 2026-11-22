package payments

import (
	"errors"
	"regexp"
	"strconv"
	"time"

	"newmill-platform/internal/ids"
)

// ChargeKind is what a charge is for. The base kinds are below; an industry
// layer may use kinds of its own ("rent"), any lower-case code of 2 to 40
// letters, digits and underscores.
type ChargeKind string

// The base kinds of charge.
const (
	// BookingFee is the price of a booking that took place.
	BookingFee ChargeKind = "booking_fee"
	// LateCancelFee is charged for a booking cancelled inside the window.
	LateCancelFee ChargeKind = "late_cancel_fee"
	// NoShowFee is charged for a booking the customer missed.
	NoShowFee ChargeKind = "no_show_fee"
	// LateFee is charged for something paid late.
	LateFee ChargeKind = "late_fee"
	// Deposit is money held against later charges.
	Deposit ChargeKind = "deposit"
	// Fee is any other fee.
	Fee ChargeKind = "fee"
	// Adjustment corrects a balance either way: positive owes more,
	// negative is a credit.
	Adjustment ChargeKind = "adjustment"
	// WriteOff gives up on money owed: always negative.
	WriteOff ChargeKind = "write_off"
)

var kindRE = regexp.MustCompile(`^[a-z][a-z0-9_]{1,39}$`)

func (k ChargeKind) valid() bool { return kindRE.MatchString(string(k)) }

// mayBeNegative reports whether a charge of kind k may have a negative
// amount. A write-off must; an adjustment may; nothing else may.
func (k ChargeKind) mayBeNegative() bool { return k == Adjustment || k == WriteOff }

// Charge is something owed. Amount is positive, except for an Adjustment,
// which may be negative (a credit), and a WriteOff, which is always
// negative; never zero.
type Charge struct {
	ID          string // uuid
	TenantID    string // uuid
	CustomerRef string // uuid of the customer, may be empty when AccountRef is set
	AccountRef  string // uuid of the account (a lease, say), may be empty
	BookingRef  string // uuid of the booking, may be empty
	Kind        ChargeKind
	Period      string    // "YYYY-MM" for a periodic charge (rent), else empty
	DueOn       time.Time // a calendar date (midnight UTC), or zero for none
	Amount      Money
	Voided      bool
	VoidedAt    *time.Time
	Synthetic   bool
	CreatedAt   time.Time
}

// FieldError reports which field of a value failed validation. It names the
// field and never repeats the value.
type FieldError struct {
	Field string
}

func (e *FieldError) Error() string { return "payments: invalid " + e.Field }

func fieldErr(name string) error { return &FieldError{Field: name} }

// IsFieldError reports whether err is a FieldError, and returns the field.
func IsFieldError(err error) (string, bool) {
	var fe *FieldError
	if errors.As(err, &fe) {
		return fe.Field, true
	}
	return "", false
}

// ValidPeriod reports whether p is a month written "YYYY-MM", years 2000 to
// 2199.
func ValidPeriod(p string) bool {
	if len(p) != 7 || p[4] != '-' {
		return false
	}
	for i, ch := range p {
		if i != 4 && (ch < '0' || ch > '9') {
			return false
		}
	}
	y, _ := strconv.Atoi(p[:4])
	m, _ := strconv.Atoi(p[5:])
	return y >= 2000 && y <= 2199 && m >= 1 && m <= 12
}

// IsDate reports whether t is a calendar date: midnight UTC.
func IsDate(t time.Time) bool {
	return t.Location() == time.UTC && t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 && t.Nanosecond() == 0
}

// refsValid checks the who-owes references shared by charges and payments.
func refsValid(customer, account, booking string) error {
	if customer == "" && account == "" {
		return fieldErr("customer_ref")
	}
	if customer != "" && !ids.IsUUID(customer) {
		return fieldErr("customer_ref")
	}
	if account != "" && !ids.IsUUID(account) {
		return fieldErr("account_ref")
	}
	if booking != "" && !ids.IsUUID(booking) {
		return fieldErr("booking_ref")
	}
	return nil
}

// Validate checks c. Its error names the field, never its value.
func (c Charge) Validate() error {
	if !ids.IsUUID(c.ID) {
		return fieldErr("id")
	}
	if !ids.IsUUID(c.TenantID) {
		return fieldErr("tenant_id")
	}
	if err := refsValid(c.CustomerRef, c.AccountRef, c.BookingRef); err != nil {
		return err
	}
	if !c.Kind.valid() {
		return fieldErr("kind")
	}
	if c.Period != "" && !ValidPeriod(c.Period) {
		return fieldErr("period")
	}
	if !c.DueOn.IsZero() && !IsDate(c.DueOn) {
		return fieldErr("due_on")
	}
	if c.Amount.Currency != USD || c.Amount.Cents == 0 {
		return fieldErr("amount")
	}
	if c.Amount.Cents < 0 && !c.Kind.mayBeNegative() {
		return fieldErr("amount")
	}
	if c.Kind == WriteOff && c.Amount.Cents > 0 {
		return fieldErr("amount")
	}
	if c.Voided != (c.VoidedAt != nil) {
		return fieldErr("voided_at")
	}
	if c.CreatedAt.IsZero() {
		return fieldErr("created_at")
	}
	return nil
}
