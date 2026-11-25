package customers

import "newmill-platform/internal/phiguard"

// customerPrefix starts every field name this package registers with phiguard.
// A field nested in a struct of Customer adds the nested name after a dot, so
// the phone of the emergency contact is "customers.emergency_contact.phone".
const customerPrefix = "customers."

// fieldSpec is one field of Customer: its snake_case name under customerPrefix and
// its sensitivity class. customerFields is the single table behind FieldNames,
// RegisterFields and Manifest, so the three cannot drift apart.
type fieldSpec struct {
	name  string
	class phiguard.Class
}

// customerFields lists every field of Customer in declaration order. The bookkeeping
// fields a record carries about itself (ids, status, timestamps and the
// synthetic flag) are P0. Everything that describes the person is P1, the
// customer's own details, contact preferences and emergency contact.
var customerFields = []fieldSpec{
	{name: "id", class: phiguard.P0},
	{name: "tenant_id", class: phiguard.P0},
	{name: "legal_name", class: phiguard.P1},
	{name: "given_name", class: phiguard.P1},
	{name: "middle_name", class: phiguard.P1},
	{name: "family_name", class: phiguard.P1},
	{name: "suffix", class: phiguard.P1},
	{name: "preferred_name", class: phiguard.P1},
	{name: "pronouns", class: phiguard.P1},
	{name: "date_of_birth", class: phiguard.P1},
	{name: "phone", class: phiguard.P1},
	{name: "email", class: phiguard.P1},
	{name: "address_line_1", class: phiguard.P1},
	{name: "address_line_2", class: phiguard.P1},
	{name: "city", class: phiguard.P1},
	{name: "region", class: phiguard.P1},
	{name: "postal_code", class: phiguard.P1},
	{name: "contact_prefs.channels", class: phiguard.P1},
	{name: "contact_prefs.allow_voicemail", class: phiguard.P1},
	{name: "emergency_contact.name", class: phiguard.P1},
	{name: "emergency_contact.relationship", class: phiguard.P1},
	{name: "emergency_contact.phone", class: phiguard.P1},
	{name: "status", class: phiguard.P0},
	{name: "created_at", class: phiguard.P0},
	{name: "updated_at", class: phiguard.P0},
	{name: "archived_at", class: phiguard.P0},
	{name: "erased_at", class: phiguard.P0},
	{name: "synthetic", class: phiguard.P0},
}

// FieldNames returns every field name RegisterFields registers and every field
// Manifest reports, each one prefixed with "customers.", in the declaration
// order of Customer. The caller gets a fresh slice and may modify it freely.
func FieldNames() []string {
	names := make([]string, 0, len(customerFields))
	for _, f := range customerFields {
		names = append(names, customerPrefix+f.name)
	}
	return names
}

// RegisterFields records the sensitivity class of every field of Customer with
// phiguard: the ids, status, timestamps and synthetic flag as P0, and every
// field that describes the person as P1. It is idempotent and safe to call
// more than once. FieldNames lists the names it registers.
func RegisterFields() {
	for _, f := range customerFields {
		phiguard.Register(customerPrefix+f.name, f.class)
	}
}
