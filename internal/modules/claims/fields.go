package claims

import "newmill-platform/internal/phiguard"

// The prefix of every field name this package registers with phiguard. Each
// type adds its own segment, and a field of a nested struct adds the nested
// name after a dot, such as "claims.claim.rendering.npi".
const prefix = "claims."

// fieldSpec is one field of a model type: its Go path (for the test that
// checks every exported field is listed), its registered name under its
// type's prefix, and its sensitivity class.
type fieldSpec struct {
	goPath string
	name   string
	class  phiguard.Class
}

// typeSpec is one model type and its fields, in declaration order.
type typeSpec struct {
	segment string // after prefix, such as "claim."
	fields  []fieldSpec
}

// specs is the single table behind FieldNames, RegisterFields and Manifest.
//
// Classes: ids, statuses, timestamps and the synthetic flag are P0, as are the
// billing provider (the clinic itself) and payer configuration. Anything that
// ties a person to care or money is P1. Diagnosis and procedure codes, and the
// lines and pointers that carry them, are P2 clinical PHI.
var specs = []typeSpec{
	{segment: "claim.", fields: []fieldSpec{
		{"ID", "id", phiguard.P0},
		{"TenantID", "tenant_id", phiguard.P0},
		{"ClientRef", "client_ref", phiguard.P1},
		{"Rendering.NPI", "rendering.npi", phiguard.P1},
		{"Rendering.Taxonomy", "rendering.taxonomy", phiguard.P1},
		{"Rendering.UserRef", "rendering.user_ref", phiguard.P1},
		{"Billing.NPI", "billing.npi", phiguard.P0},
		{"Billing.Taxonomy", "billing.taxonomy", phiguard.P0},
		{"Billing.UserRef", "billing.user_ref", phiguard.P0},
		{"PayerRef", "payer_ref", phiguard.P1},
		{"PayerID", "payer_id", phiguard.P1},
		{"MemberID", "member_id", phiguard.P1},
		{"Relationship", "relationship", phiguard.P1},
		{"Diagnoses", "diagnoses", phiguard.P2},
		{"Lines", "lines", phiguard.P2},
		{"Frequency", "frequency", phiguard.P0},
		{"OriginalRef", "original_ref", phiguard.P1},
		{"Status", "status", phiguard.P0},
		{"TotalCents", "total_cents", phiguard.P1},
		{"Synthetic", "synthetic", phiguard.P0},
		{"CreatedAt", "created_at", phiguard.P0},
		{"UpdatedAt", "updated_at", phiguard.P0},
	}},
	{segment: "service_line.", fields: []fieldSpec{
		{"ServiceDate", "service_date", phiguard.P1},
		{"Code", "code", phiguard.P2},
		{"Modifiers", "modifiers", phiguard.P2},
		{"Units", "units", phiguard.P1},
		{"ChargeCents", "charge_cents", phiguard.P1},
		{"PlaceOfService", "place_of_service", phiguard.P1},
		{"DiagPointers", "diag_pointers", phiguard.P2},
	}},
	{segment: "remittance.", fields: []fieldSpec{
		{"ID", "id", phiguard.P0},
		{"TenantID", "tenant_id", phiguard.P0},
		{"ClaimRef", "claim_ref", phiguard.P0},
		{"PayerClaimControlNumber", "payer_claim_control_number", phiguard.P1},
		{"StatusCode", "status_code", phiguard.P1},
		{"ChargeCents", "charge_cents", phiguard.P1},
		{"PaidCents", "paid_cents", phiguard.P1},
		{"PatientRespCents", "patient_resp_cents", phiguard.P1},
		{"Adjustments", "adjustments", phiguard.P1},
		{"Lines", "lines", phiguard.P2},
		{"ReceivedAt", "received_at", phiguard.P0},
		{"Synthetic", "synthetic", phiguard.P0},
	}},
	{segment: "adjustment.", fields: []fieldSpec{
		{"Group", "group", phiguard.P1},
		{"Reason", "reason", phiguard.P1},
		{"AmountCents", "amount_cents", phiguard.P1},
		{"Quantity", "quantity", phiguard.P1},
	}},
	{segment: "line_payment.", fields: []fieldSpec{
		{"LineNumber", "line_number", phiguard.P1},
		{"Code", "code", phiguard.P2},
		{"Modifiers", "modifiers", phiguard.P2},
		{"ChargeCents", "charge_cents", phiguard.P1},
		{"PaidCents", "paid_cents", phiguard.P1},
		{"Units", "units", phiguard.P1},
		{"Adjustments", "adjustments", phiguard.P1},
	}},
	{segment: "payer.", fields: []fieldSpec{
		{"ID", "id", phiguard.P0},
		{"TenantID", "tenant_id", phiguard.P0},
		{"Name", "name", phiguard.P0},
		{"PayerID", "payer_id", phiguard.P0},
		{"Synthetic", "synthetic", phiguard.P0},
	}},
	{segment: "coverage.", fields: []fieldSpec{
		{"ID", "id", phiguard.P0},
		{"TenantID", "tenant_id", phiguard.P0},
		{"ClientRef", "client_ref", phiguard.P1},
		{"PayerRef", "payer_ref", phiguard.P1},
		{"MemberID", "member_id", phiguard.P1},
		{"Relationship", "relationship", phiguard.P1},
		{"Priority", "priority", phiguard.P1},
		{"EffectiveFrom", "effective_from", phiguard.P1},
		{"EffectiveTo", "effective_to", phiguard.P1},
		{"Subscriber.Family", "subscriber.family", phiguard.P1},
		{"Subscriber.Given", "subscriber.given", phiguard.P1},
		{"Subscriber.Middle", "subscriber.middle", phiguard.P1},
		{"Subscriber.Suffix", "subscriber.suffix", phiguard.P1},
		{"Subscriber.DateOfBirth", "subscriber.date_of_birth", phiguard.P1},
		{"Subscriber.Sex", "subscriber.sex", phiguard.P1},
		{"Subscriber.Address.Line1", "subscriber.address.line1", phiguard.P1},
		{"Subscriber.Address.Line2", "subscriber.address.line2", phiguard.P1},
		{"Subscriber.Address.City", "subscriber.address.city", phiguard.P1},
		{"Subscriber.Address.State", "subscriber.address.state", phiguard.P1},
		{"Subscriber.Address.Zip", "subscriber.address.zip", phiguard.P1},
		{"Synthetic", "synthetic", phiguard.P0},
		{"CreatedAt", "created_at", phiguard.P0},
		{"UpdatedAt", "updated_at", phiguard.P0},
	}},
}

// FieldNames returns every field name RegisterFields registers and Manifest
// reports, in table order. The caller gets a fresh slice.
func FieldNames() []string {
	var names []string
	for _, t := range specs {
		for _, f := range t.fields {
			names = append(names, prefix+t.segment+f.name)
		}
	}
	return names
}

// RegisterFields records the sensitivity class of every field of this
// package with phiguard. It is idempotent and safe to call more than once.
func RegisterFields() {
	for _, t := range specs {
		for _, f := range t.fields {
			phiguard.Register(prefix+t.segment+f.name, f.class)
		}
	}
}

// LogAllowList returns the log keys this module may emit through
// phiguard.NewAllowHandler: the coarse labels every log line carries and the
// P0 fields of the table above, never a P1 or higher field. The caller gets a
// fresh slice.
func LogAllowList() []string {
	keys := []string{"action", "outcome", "code", "tenant_id", "user_id", "object_type", "object_id"}
	for _, t := range specs {
		for _, f := range t.fields {
			if f.class == phiguard.P0 {
				keys = append(keys, prefix+t.segment+f.name)
			}
		}
	}
	return keys
}
