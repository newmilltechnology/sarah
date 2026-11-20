package property

import (
	"time"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/payments"
)

// ChargeKind is what a lease charge is for.
type ChargeKind string

// The kinds of lease charge.
const (
	RentCharge    ChargeKind = "rent"
	LateFee       ChargeKind = "late_fee"
	DepositCharge ChargeKind = "deposit"
	OtherFee      ChargeKind = "fee"
	Adjustment    ChargeKind = "adjustment"
)

func (k ChargeKind) valid() bool {
	switch k {
	case RentCharge, LateFee, DepositCharge, OtherFee, Adjustment:
		return true
	}
	return false
}

// Charge is something owed on a lease. P1. Rent and late fees carry the
// Period they are for ("2026-12"); the database holds one rent and one late
// fee per lease per period. Amount is positive, except an Adjustment, which
// may be a credit, never zero.
type Charge struct {
	ID        string // uuid
	TenantID  string // uuid
	LeaseID   string // uuid
	Kind      ChargeKind
	Period    string // "YYYY-MM" for rent and late fees, else empty
	Amount    payments.Money
	DueOn     time.Time // a calendar date
	Voided    bool
	VoidedAt  *time.Time
	Synthetic bool
	CreatedAt time.Time
}

// Validate checks c. Its error names the field, never its value.
func (c Charge) Validate() error {
	periodic := c.Kind == RentCharge || c.Kind == LateFee
	switch {
	case !ids.IsUUID(c.ID):
		return fieldErr("id")
	case !ids.IsUUID(c.TenantID):
		return fieldErr("tenant_id")
	case !ids.IsUUID(c.LeaseID):
		return fieldErr("lease_id")
	case !c.Kind.valid():
		return fieldErr("kind")
	case periodic && !ValidPeriod(c.Period), !periodic && c.Period != "":
		return fieldErr("period")
	case c.Amount.Currency != payments.USD || c.Amount.Cents == 0 || (c.Kind != Adjustment && c.Amount.Cents < 0):
		return fieldErr("amount")
	case c.Amount.Cents > MaxRentCents || c.Amount.Cents < -MaxRentCents:
		return fieldErr("amount")
	case !isDate(c.DueOn):
		return fieldErr("due_on")
	case c.Voided != (c.VoidedAt != nil):
		return fieldErr("voided_at")
	case !c.Synthetic:
		return fieldErr("synthetic")
	case c.CreatedAt.IsZero():
		return fieldErr("created_at")
	}
	return nil
}

// Payment is money paid on a lease. P1. Method, Status and the refund rules
// are the payments module's own.
type Payment struct {
	ID             string // uuid
	TenantID       string // uuid
	LeaseID        string // uuid
	ResidentID     string // uuid of the resident who paid, may be empty
	Amount         payments.Money
	Method         payments.Method
	Status         payments.PaymentStatus
	ProcessorRef   string // empty unless Method is card
	IdempotencyKey string
	Refunded       payments.Money
	Synthetic      bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// asPayments is p in the payments module's shape, the lease standing in for
// the client, so the payments module's rules and balance apply unchanged.
func (p Payment) asPayments() payments.Payment {
	return payments.Payment{
		ID: p.ID, TenantID: p.TenantID, ClientRef: p.LeaseID, Amount: p.Amount, Method: p.Method,
		Status: p.Status, ProcessorRef: p.ProcessorRef, IdempotencyKey: p.IdempotencyKey,
		Refunded: p.Refunded, Synthetic: p.Synthetic, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
}

// Validate checks p by the payments module's payment rules, plus the lease
// and resident ids. Its error names the field, never its value.
func (p Payment) Validate() error {
	switch {
	case !ids.IsUUID(p.LeaseID):
		return fieldErr("lease_id")
	case p.ResidentID != "" && !ids.IsUUID(p.ResidentID):
		return fieldErr("resident_id")
	case !p.Synthetic:
		return fieldErr("synthetic")
	}
	if err := p.asPayments().Validate(); err != nil {
		if f, ok := payments.IsFieldError(err); ok {
			return fieldErr(f)
		}
		return fieldErr("payment")
	}
	return nil
}

// Balance returns what is owed on one lease: non-voided charges less what
// was kept of succeeded and refunded payments, by the payments module's own
// Balance. Positive means owed; negative a credit. Rows of more than one
// lease or tenant are refused.
func Balance(charges []Charge, pays []Payment) (payments.Money, error) {
	cs := make([]payments.Charge, len(charges))
	for i, c := range charges {
		cs[i] = payments.Charge{ID: c.ID, TenantID: c.TenantID, ClientRef: c.LeaseID, Kind: payments.Adjustment,
			Amount: c.Amount, Voided: c.Voided, VoidedAt: c.VoidedAt, Synthetic: c.Synthetic, CreatedAt: c.CreatedAt}
	}
	ps := make([]payments.Payment, len(pays))
	for i, p := range pays {
		ps[i] = p.asPayments()
	}
	return payments.Balance(cs, ps)
}
