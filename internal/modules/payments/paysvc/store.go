// Package paysvc is the payments module's service: it records fees from
// appointment outcomes, takes payments through a processor, voids charges,
// refunds payments and shows a client's ledger, each behind the core's
// decision (internal/guard) and audited by id only.
package paysvc

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/modules/payments"
)

// Errors a Store returns.
var (
	ErrNotFound       = errors.New("paysvc: not found")
	ErrDuplicate      = errors.New("paysvc: duplicate")
	ErrAlreadyVoided  = errors.New("paysvc: charge already voided")
	ErrNotPending     = errors.New("paysvc: payment is not pending")
	ErrRefundTooLarge = errors.New("paysvc: refund larger than what is left")
	ErrNotRefundable  = errors.New("paysvc: payment cannot be refunded")
)

// Store keeps charges, payments and refunds. Every call names its tenant,
// and an implementation never returns another tenant's rows.
type Store interface {
	// InsertCharge saves c. A second non-voided fee of the same kind for
	// the same appointment is ErrDuplicate.
	InsertCharge(ctx context.Context, c payments.Charge, by string) error
	// GetCharge returns one charge, or ErrNotFound.
	GetCharge(ctx context.Context, tenantID, chargeID string) (payments.Charge, error)
	// VoidCharge marks a charge voided at at; ErrNotFound or
	// ErrAlreadyVoided.
	VoidCharge(ctx context.Context, tenantID, chargeID, by string, at time.Time) error
	// InsertPayment saves p, normally pending. A reused idempotency key is
	// ErrDuplicate.
	InsertPayment(ctx context.Context, p payments.Payment, processorName, by string) error
	// FinishPayment moves a pending payment to succeeded or failed, with
	// the processor's reference and decline code; ErrNotFound or
	// ErrNotPending.
	FinishPayment(ctx context.Context, tenantID, paymentID string, status payments.PaymentStatus, processorRef, declineCode string, at time.Time) (payments.Payment, error)
	// GetPayment returns one payment, or ErrNotFound.
	GetPayment(ctx context.Context, tenantID, paymentID string) (payments.Payment, error)
	// AddRefund records a refund of amount on a succeeded or partly refunded
	// payment and moves its status, all at once. ErrNotFound,
	// ErrNotRefundable or ErrRefundTooLarge.
	AddRefund(ctx context.Context, r Refund) (payments.Payment, error)
	// ListForClient returns a client's charges and payments, oldest first.
	ListForClient(ctx context.Context, tenantID, clientID string) ([]payments.Charge, []payments.Payment, error)
}

// Refund is one refund as the store records it.
type Refund struct {
	ID             string
	TenantID       string
	PaymentID      string
	Amount         payments.Money
	RefundRef      string
	IdempotencyKey string
	By             string
	Synthetic      bool
	At             time.Time
}
