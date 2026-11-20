// Package processor is the boundary between Bedstone and a card processor
// that uses hosted card fields: the card number is typed into the
// processor's own form, which hands Bedstone an opaque payment-method token.
// Bedstone sends the token and an amount, and keeps the processor's reference.
//
// The processor vendor is not chosen yet; it is a gate that Nicky approves by
// name. Until then the module runs against fakeproc.
package processor

import (
	"context"
	"errors"

	"newmill-platform/internal/modules/payments"
)

// Errors a Processor or a request's Validate returns.
var (
	ErrInvalidRequest = errors.New("processor: invalid request")
	ErrUnknownCharge  = errors.New("processor: unknown or unrefundable charge")
	ErrRefundTooLarge = errors.New("processor: refund larger than what is left of the charge")
)

// ChargeRequest is everything a processor ever receives for a charge. No
// client name, email, phone, appointment, clinician or description is ever
// sent: minimum necessary.
type ChargeRequest struct {
	IdempotencyKey     string
	Amount             payments.Money
	PaymentMethodToken string // from the processor's hosted fields
	Reference          string // Bedstone's payment id, an opaque uuid
}

// ChargeResult is the processor's answer to a charge.
type ChargeResult struct {
	ProcessorRef string
	Status       payments.PaymentStatus // succeeded or failed
	DeclineCode  string                 // a short code such as "card_declined"; never message text
}

// RefundRequest gives back part or all of a charge.
type RefundRequest struct {
	IdempotencyKey string
	ProcessorRef   string
	Amount         payments.Money
}

// RefundResult is the processor's answer to a refund.
type RefundResult struct {
	RefundRef string
}

// Processor charges and refunds through a card processor. A decline is a
// ChargeResult with Status failed and a nil error. An error means the outcome
// is unknown (network, timeout): the caller retries with the same
// IdempotencyKey.
type Processor interface {
	Name() string
	Charge(ctx context.Context, req ChargeRequest) (ChargeResult, error)
	Refund(ctx context.Context, req RefundRequest) (RefundResult, error)
}

// InvalidField is an ErrInvalidRequest naming the bad field, never its value.
type InvalidField struct{ Field string }

func (e *InvalidField) Error() string { return "processor: invalid request: " + e.Field }

// Unwrap makes errors.Is(err, ErrInvalidRequest) true.
func (e *InvalidField) Unwrap() error { return ErrInvalidRequest }

func invalid(field string) error { return &InvalidField{Field: field} }

func checkAmount(m payments.Money) error {
	if m.Currency != payments.USD || m.Cents <= 0 {
		return invalid("amount")
	}
	return nil
}

// Validate checks r. Its error names the field, never its value.
func (r ChargeRequest) Validate() error {
	if r.IdempotencyKey == "" {
		return invalid("idempotency_key")
	}
	if err := checkAmount(r.Amount); err != nil {
		return err
	}
	if r.PaymentMethodToken == "" {
		return invalid("payment_method_token")
	}
	if r.Reference == "" {
		return invalid("reference")
	}
	return nil
}

// Validate checks r. Its error names the field, never its value.
func (r RefundRequest) Validate() error {
	if r.IdempotencyKey == "" {
		return invalid("idempotency_key")
	}
	if r.ProcessorRef == "" {
		return invalid("processor_ref")
	}
	return checkAmount(r.Amount)
}
