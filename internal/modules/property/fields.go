package property

import "newmill-platform/internal/phiguard"

// Field name prefixes used with phiguard.
const (
	propertyPrefix = "property.property."
	unitPrefix     = "property.unit."
	residentPrefix = "property.resident."
	leasePrefix    = "property.lease."
	chargePrefix   = "property.charge."
	paymentPrefix  = "property.payment."
	requestPrefix  = "property.request."
	documentPrefix = "property.document."
	vendorPrefix   = "property.vendor."
	mediaPrefix    = "property.media."
	settingsPrefix = "property.settings."
	depositPrefix  = "property.deposit_item."
	settlePrefix   = "property.deposit_settlement."
)

// The fields of each type, in declaration order; a test holds each table to
// its struct.
var (
	propertyFields = []string{"id", "tenant_id", "name", "street", "city", "region", "postal_code", "kind",
		"archived", "synthetic", "created_at"}
	unitFields = []string{"id", "tenant_id", "property_id", "label", "bedrooms", "bathrooms", "half_baths",
		"square_feet", "market_rent", "status", "synthetic", "created_at"}
	residentFields = []string{"id", "tenant_id", "first_name", "last_name", "email", "phone", "email_ok",
		"sms_ok", "archived", "synthetic", "created_at", "erased_at"}
	leaseFields = []string{"id", "tenant_id", "unit_id", "resident_ids", "start", "end", "rent", "deposit",
		"due_day", "status", "ended_on", "synthetic", "created_at"}
	chargeFields = []string{"id", "tenant_id", "lease_id", "kind", "period", "amount", "due_on", "voided",
		"voided_at", "synthetic", "created_at"}
	paymentFields = []string{"id", "tenant_id", "lease_id", "resident_id", "amount", "method", "status",
		"processor_ref", "idempotency_key", "refunded", "synthetic", "created_at", "updated_at"}
	requestFields = []string{"id", "tenant_id", "unit_id", "resident_id", "category", "priority", "summary",
		"details", "status", "scheduled_for", "closed_at", "emergency", "assignee_user_id", "assignee_vendor_id",
		"decline_reason", "synthetic", "created_at", "updated_at"}
	mediaFields    = []string{"id", "tenant_id", "request_id", "kind", "phase", "location", "upload_id", "sha256", "size", "content_type", "received_at", "created_by", "synthetic", "created_at", "erased_at"}
	vendorFields   = []string{"id", "tenant_id", "name", "trade", "phone", "email", "archived", "synthetic", "created_at"}
	documentFields = []string{"id", "tenant_id", "owner_type", "owner_id", "title", "kind", "content_type",
		"size", "sha256", "synthetic", "created_at", "erased_at", "by_upload", "upload_id", "created_by"}
	depositFields  = []string{"id", "tenant_id", "lease_id", "description", "amount", "voided", "synthetic", "created_at"}
	settleFields   = []string{"id", "tenant_id", "lease_id", "settled_on", "held", "deductions", "charge_id", "synthetic", "created_at"}
	settingsFields = []string{"enabled", "rent_due_day", "grace_days", "late_fee", "reminder_days_before",
		"reminder_channel", "late_notice", "take_cards", "sender_name", "keep_days", "after_hours_phone", "time_zone"}
)

type classedField struct {
	name  string
	class phiguard.Class
}

// allFields is the one table RegisterFields, FieldNames and Manifest read.
// Properties, units and settings are business data (P0); everything that
// names or concerns a resident is P1.
func allFields() []classedField {
	var out []classedField
	for _, g := range []struct {
		prefix string
		fields []string
		class  phiguard.Class
	}{
		{propertyPrefix, propertyFields, phiguard.P0},
		{unitPrefix, unitFields, phiguard.P0},
		{residentPrefix, residentFields, phiguard.P1},
		{leasePrefix, leaseFields, phiguard.P1},
		{chargePrefix, chargeFields, phiguard.P1},
		{paymentPrefix, paymentFields, phiguard.P1},
		{requestPrefix, requestFields, phiguard.P1},
		{documentPrefix, documentFields, phiguard.P1},
		{vendorPrefix, vendorFields, phiguard.P0},
		{mediaPrefix, mediaFields, phiguard.P1},
		{depositPrefix, depositFields, phiguard.P1},
		{settlePrefix, settleFields, phiguard.P1},
		{settingsPrefix, settingsFields, phiguard.P0},
	} {
		for _, f := range g.fields {
			out = append(out, classedField{g.prefix + f, g.class})
		}
	}
	return out
}

// FieldNames returns every field name RegisterFields registers. The caller
// gets a fresh slice.
func FieldNames() []string {
	fs := allFields()
	names := make([]string, len(fs))
	for i, f := range fs {
		names[i] = f.name
	}
	return names
}

// RegisterFields records the class of every field of this module with
// phiguard. It is idempotent.
func RegisterFields() {
	for _, f := range allFields() {
		phiguard.Register(f.name, f.class)
	}
}
