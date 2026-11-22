package payments

import "newmill-platform/internal/phiguard"

// Field name prefixes used with phiguard.
const (
	chargePrefix   = "payments.charge."
	paymentPrefix  = "payments.payment."
	settingsPrefix = "payments.settings."
)

// chargeFields are the fields of Charge, in declaration order. Each is P1:
// what a person owes is personal data.
var chargeFields = []string{
	"id", "tenant_id", "customer_ref", "account_ref", "booking_ref", "kind",
	"period", "due_on", "amount", "voided", "voided_at", "synthetic",
	"created_at",
}

// paymentFields are the fields of Payment, in declaration order. Each is P1:
// what a person paid is personal data.
var paymentFields = []string{
	"id", "tenant_id", "customer_ref", "account_ref", "booking_ref", "amount", "method",
	"status", "processor_ref", "idempotency_key", "refunded", "synthetic",
	"created_at", "updated_at",
}

// settingsFields are the fields of Config: business configuration, P0.
var settingsFields = []string{
	"enabled", "charge_attended", "late_cancel_fee", "no_show_fee",
}

type classedField struct {
	name  string
	class phiguard.Class
}

// allFields is the one table RegisterFields, FieldNames and Manifest read.
func allFields() []classedField {
	out := make([]classedField, 0, len(chargeFields)+len(paymentFields)+len(settingsFields))
	for _, f := range chargeFields {
		out = append(out, classedField{chargePrefix + f, phiguard.P1})
	}
	for _, f := range paymentFields {
		out = append(out, classedField{paymentPrefix + f, phiguard.P1})
	}
	for _, f := range settingsFields {
		out = append(out, classedField{settingsPrefix + f, phiguard.P0})
	}
	return out
}

// FieldNames returns every field name RegisterFields registers: the charge
// fields, then the payment fields, then the settings fields. The caller gets
// a fresh slice.
func FieldNames() []string {
	fs := allFields()
	names := make([]string, len(fs))
	for i, f := range fs {
		names[i] = f.name
	}
	return names
}

// RegisterFields records the class of every field of this module with
// phiguard: Charge and Payment fields as P1, Config fields as P0. It is
// idempotent.
func RegisterFields() {
	for _, f := range allFields() {
		phiguard.Register(f.name, f.class)
	}
}
