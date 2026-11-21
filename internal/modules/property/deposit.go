package property

import (
	"strings"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/payments"
)

// MaxDepositItemText is the longest description of a deposit deduction.
const MaxDepositItemText = 200

// DepositItem is one itemized deduction from a lease's security deposit,
// such as "Carpet cleaning, bedroom". P1: it is on a resident's statement.
// It names the work, never a person. Voided items stay, marked void, until
// the deposit is settled; after that nothing changes.
type DepositItem struct {
	ID          string // uuid
	TenantID    string // uuid
	LeaseID     string // uuid
	Description string
	Amount      payments.Money // positive
	Voided      bool
	Synthetic   bool
	CreatedAt   time.Time
}

// Validate checks d. Its error names the field, never its value.
func (d DepositItem) Validate() error {
	text := strings.TrimSpace(d.Description)
	switch {
	case !ids.IsUUID(d.ID):
		return fieldErr("id")
	case !ids.IsUUID(d.TenantID):
		return fieldErr("tenant_id")
	case !ids.IsUUID(d.LeaseID):
		return fieldErr("lease_id")
	case text == "" || text != d.Description || utf8.RuneCountInString(text) > MaxDepositItemText || !utf8.ValidString(text) || strings.ContainsAny(text, "\r\n"):
		return fieldErr("description")
	case d.Amount.Currency != payments.USD || d.Amount.Cents <= 0 || d.Amount.Cents > MaxRentCents:
		return fieldErr("amount")
	case !d.Synthetic:
		return fieldErr("synthetic")
	case d.CreatedAt.IsZero():
		return fieldErr("created_at")
	}
	return nil
}

// DepositSettlement closes a lease's deposit once the lease has ended: the
// deposit held is applied to the ledger and the deductions charged, in one
// adjustment (ChargeID; empty when they cancel out). What is left on the
// ledger then is the refund due (a credit) or what is still owed.
type DepositSettlement struct {
	ID         string // uuid
	TenantID   string // uuid
	LeaseID    string // uuid
	SettledOn  time.Time
	Held       payments.Money // the deposit charged on the lease
	Deductions payments.Money // the non-voided items
	ChargeID   string         // uuid of the adjustment, or empty
	Synthetic  bool
	CreatedAt  time.Time
}

// Validate checks s. Its error names the field, never its value.
func (s DepositSettlement) Validate() error {
	switch {
	case !ids.IsUUID(s.ID):
		return fieldErr("id")
	case !ids.IsUUID(s.TenantID):
		return fieldErr("tenant_id")
	case !ids.IsUUID(s.LeaseID):
		return fieldErr("lease_id")
	case !isDate(s.SettledOn):
		return fieldErr("settled_on")
	case s.Held.Currency != payments.USD || s.Held.Cents < 0 || s.Held.Cents > MaxRentCents*12:
		return fieldErr("held")
	case s.Deductions.Currency != payments.USD || s.Deductions.Cents < 0 || s.Deductions.Cents > MaxRentCents*12:
		return fieldErr("deductions")
	case s.ChargeID != "" && !ids.IsUUID(s.ChargeID), (s.ChargeID == "") != (s.Held.Cents == s.Deductions.Cents):
		return fieldErr("charge_id")
	case !s.Synthetic:
		return fieldErr("synthetic")
	case s.CreatedAt.IsZero():
		return fieldErr("created_at")
	}
	return nil
}
