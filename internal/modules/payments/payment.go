package payments

import (
	"errors"
	"time"

	"newmill-platform/internal/ids"
)

// Method is how a payment was made.
type Method string

// The payment methods.
const (
	Card  Method = "card"
	Cash  Method = "cash"
	Check Method = "check"
)

func (m Method) valid() bool {
	switch m {
	case Card, Cash, Check:
		return true
	}
	return false
}

// PaymentStatus is the lifecycle status of a Payment.
type PaymentStatus string

// The statuses a payment can hold.
const (
	Pending        PaymentStatus = "pending"
	Succeeded      PaymentStatus = "succeeded"
	Failed         PaymentStatus = "failed"
	Refunded       PaymentStatus = "refunded"
	PartlyRefunded PaymentStatus = "partly_refunded"
)

func (s PaymentStatus) valid() bool {
	switch s {
	case Pending, Succeeded, Failed, Refunded, PartlyRefunded:
		return true
	}
	return false
}

// ErrInvalidPaymentTransition is the single error PaymentTransition returns.
// It never repeats the statuses.
var ErrInvalidPaymentTransition = errors.New("payments: invalid payment status transition")

var paymentTransitions = map[PaymentStatus]map[PaymentStatus]bool{
	Pending:        {Succeeded: true, Failed: true},
	Succeeded:      {Refunded: true, PartlyRefunded: true},
	PartlyRefunded: {PartlyRefunded: true, Refunded: true},
}

// PaymentTransition returns nil when a payment may move from one status to
// another and ErrInvalidPaymentTransition when it may not. The allowed moves:
//
//	pending         -> succeeded, failed
//	succeeded       -> refunded, partly_refunded
//	partly_refunded -> partly_refunded (a further partial refund), refunded
//
// Failed and refunded are final.
func PaymentTransition(from, to PaymentStatus) error {
	if !from.valid() || !to.valid() || !paymentTransitions[from][to] {
		return ErrInvalidPaymentTransition
	}
	return nil
}

// Payment is money paid by a customer, onto an account, or both. Amount is
// positive. Refunded is how much of it has been given back.
type Payment struct {
	ID             string // uuid
	TenantID       string // uuid
	CustomerRef    string // uuid of the customer who paid, may be empty when AccountRef is set
	AccountRef     string // uuid of the account paid onto (a lease, say), may be empty
	BookingRef     string // uuid, may be empty; set when the payment is for one booking
	Amount         Money
	Method         Method
	Status         PaymentStatus
	ProcessorRef   string // the processor's reference; empty unless Method is Card
	IdempotencyKey string
	Refunded       Money
	Synthetic      bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Validate checks p. Its error names the field, never its value.
func (p Payment) Validate() error {
	if !ids.IsUUID(p.ID) {
		return fieldErr("id")
	}
	if !ids.IsUUID(p.TenantID) {
		return fieldErr("tenant_id")
	}
	if err := refsValid(p.CustomerRef, p.AccountRef, p.BookingRef); err != nil {
		return err
	}
	if p.Amount.Currency != USD || p.Amount.Cents <= 0 {
		return fieldErr("amount")
	}
	if !p.Method.valid() {
		return fieldErr("method")
	}
	if !p.Status.valid() {
		return fieldErr("status")
	}
	switch {
	case p.Method != Card && p.ProcessorRef != "":
		return fieldErr("processor_ref")
	case p.Method == Card && p.Status != Pending && p.ProcessorRef == "":
		return fieldErr("processor_ref")
	}
	if p.IdempotencyKey == "" {
		return fieldErr("idempotency_key")
	}
	if p.Refunded.Cents != 0 && p.Refunded.Currency != p.Amount.Currency {
		return fieldErr("refunded")
	}
	if p.Refunded.Cents < 0 || p.Refunded.Cents > p.Amount.Cents {
		return fieldErr("refunded")
	}
	refundStatus := p.Status == Refunded || p.Status == PartlyRefunded
	if !refundStatus && p.Refunded.Cents != 0 {
		return fieldErr("refunded")
	}
	if refundStatus && p.Refunded.Cents == 0 {
		return fieldErr("refunded")
	}
	if p.Status == Refunded && p.Refunded.Cents != p.Amount.Cents {
		return fieldErr("refunded")
	}
	if p.Status == PartlyRefunded && p.Refunded.Cents == p.Amount.Cents {
		return fieldErr("refunded")
	}
	if p.CreatedAt.IsZero() {
		return fieldErr("created_at")
	}
	return nil
}
