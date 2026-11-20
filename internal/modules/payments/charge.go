package payments

import (
	"errors"
	"time"

	"newmill-platform/internal/ids"
)

// ChargeKind is what a charge is for.
type ChargeKind string

// The kinds of charge.
const (
	SessionFee    ChargeKind = "session_fee"
	LateCancelFee ChargeKind = "late_cancel_fee"
	NoShowFee     ChargeKind = "no_show_fee"
	Adjustment    ChargeKind = "adjustment"
)

func (k ChargeKind) valid() bool {
	switch k {
	case SessionFee, LateCancelFee, NoShowFee, Adjustment:
		return true
	}
	return false
}

// Charge is something a client owes. Amount is positive, except for an
// Adjustment, which may be negative (a credit) but is never zero.
type Charge struct {
	ID             string // uuid
	TenantID       string // uuid
	ClientRef      string // uuid of the client record, never client details
	AppointmentRef string // uuid, may be empty when not tied to an appointment
	Kind           ChargeKind
	Amount         Money
	Voided         bool
	VoidedAt       *time.Time
	Synthetic      bool
	CreatedAt      time.Time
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

// Validate checks c. Its error names the field, never its value.
func (c Charge) Validate() error {
	if !ids.IsUUID(c.ID) {
		return fieldErr("id")
	}
	if !ids.IsUUID(c.TenantID) {
		return fieldErr("tenant_id")
	}
	if !ids.IsUUID(c.ClientRef) {
		return fieldErr("client_ref")
	}
	if c.AppointmentRef != "" && !ids.IsUUID(c.AppointmentRef) {
		return fieldErr("appointment_ref")
	}
	if !c.Kind.valid() {
		return fieldErr("kind")
	}
	if c.Amount.Currency != USD {
		return fieldErr("amount")
	}
	if c.Amount.Cents == 0 || (c.Kind != Adjustment && c.Amount.Cents < 0) {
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
