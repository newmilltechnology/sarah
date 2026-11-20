package estimates

import "newmill-platform/internal/phiguard"

// field is one registered field: its full phiguard name and its class.
type field struct {
	name  string
	class phiguard.Class
}

// group lists the fields of one type under its prefix, each at class
// unless named in p2 (P2) or p1 (P1).
func group(prefix string, class phiguard.Class, names []string, raised map[string]phiguard.Class) []field {
	out := make([]field, 0, len(names))
	for _, n := range names {
		c := class
		if r, ok := raised[n]; ok {
			c = r
		}
		out = append(out, field{name: prefix + n, class: c})
	}
	return out
}

// fieldTable is every field of the module, in a fixed order: the fee
// schedule and clinician billing are configuration (P0); the billing
// identity is P0 except its TIN (P1, so it never reaches a log); the
// self-pay flag and every document field are P1; diagnosis codes, the
// pointers into them and the issued page (which prints them) are P2.
var fieldTable = func() []field {
	diag := map[string]phiguard.Class{"diagnoses": phiguard.P2, "diag_pointers": phiguard.P2, "doc_html": phiguard.P2}
	var t []field
	t = append(t, group("estimates.fee.", phiguard.P0, []string{
		"id", "tenant_id", "appointment_type_id", "code", "label", "price_cents", "default_units", "active",
	}, nil)...)
	t = append(t, group("estimates.billing_identity.", phiguard.P0, []string{
		"tenant_id", "legal_name", "npi", "tin", "address_line1", "address_line2", "city", "state", "postal", "phone", "default_pos",
	}, map[string]phiguard.Class{"tin": phiguard.P1})...)
	t = append(t, group("estimates.clinician_billing.", phiguard.P0, []string{
		"tenant_id", "user_id", "npi", "licence_type", "licence_state", "taxonomy",
	}, nil)...)
	t = append(t, group("estimates.self_pay.", phiguard.P1, []string{
		"tenant_id", "client_ref", "self_pay",
	}, nil)...)
	t = append(t, group("estimates.gfe.", phiguard.P1, []string{
		"id", "tenant_id", "client_ref", "client_name", "client_dob", "primary_service", "scheduled_on",
		"recur_every", "recur_count", "recur_from", "recur_to", "diagnoses", "status", "due_by", "issued_at",
		"delivery", "supersedes_id", "doc_sha256", "doc_html", "synthetic", "created_at", "updated_at",
	}, diag)...)
	t = append(t, group("estimates.gfe_line.", phiguard.P1, []string{
		"id", "tenant_id", "gfe_id", "position", "rendering_clinician_id", "date_of_service", "code", "modifiers",
		"label", "units", "charge_cents", "place_of_service", "diag_pointers", "rendering_npi", "synthetic",
	}, diag)...)
	t = append(t, group("estimates.superbill.", phiguard.P1, []string{
		"id", "tenant_id", "client_ref", "client_name", "client_dob", "client_address", "period_from", "period_to",
		"diagnoses", "issued_at", "doc_sha256", "doc_html", "synthetic", "created_at",
	}, diag)...)
	t = append(t, group("estimates.superbill_line.", phiguard.P1, []string{
		"id", "tenant_id", "superbill_id", "position", "appointment_ref", "date_of_service", "code", "modifiers",
		"label", "units", "charge_cents", "place_of_service", "diag_pointers", "rendering_npi", "paid_cents", "synthetic",
	}, diag)...)
	return t
}()

// FieldNames returns every field name RegisterFields registers, in a fixed
// order. The caller gets a fresh slice.
func FieldNames() []string {
	out := make([]string, len(fieldTable))
	for i, f := range fieldTable {
		out[i] = f.name
	}
	return out
}

// RegisterFields records the class of every field of this module with
// phiguard. It is idempotent.
func RegisterFields() {
	for _, f := range fieldTable {
		phiguard.Register(f.name, f.class)
	}
}
