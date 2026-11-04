package clientrecord

import "newmill-platform/internal/phiguard"

// clientPrefix starts every field name this package registers with phiguard.
// A field nested in a struct of Client adds the nested name after a dot, so
// the phone of the emergency contact is "client_record.emergency_contact.phone".
const clientPrefix = "client_record."

// fieldSpec is one field of Client: its snake_case name under clientPrefix and
// its sensitivity class. clientFields is the single table behind FieldNames,
// RegisterFields and Manifest, so the three cannot drift apart.
type fieldSpec struct {
	name  string
	class phiguard.Class
}

// clientFields lists every field of Client in declaration order. The bookkeeping
// fields a record carries about itself (ids, status, timestamps and the
// synthetic flag) are P0. Everything that describes the person is P1, the
// client's own details, contact preferences and emergency contact.
var clientFields = []fieldSpec{
	{name: "id", class: phiguard.P0},
	{name: "tenant_id", class: phiguard.P0},
	{name: "legal_name", class: phiguard.P1},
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
	{name: "synthetic", class: phiguard.P0},
}

// FieldNames returns every field name RegisterFields registers and every field
// Manifest reports, each one prefixed with "client_record.", in the declaration
// order of Client. The caller gets a fresh slice and may modify it freely.
func FieldNames() []string {
	names := make([]string, 0, len(clientFields))
	for _, f := range clientFields {
		names = append(names, clientPrefix+f.name)
	}
	return names
}

// RegisterFields records the sensitivity class of every field of Client with
// phiguard: the ids, status, timestamps and synthetic flag as P0, and every
// field that describes the person as P1. It is idempotent and safe to call
// more than once. FieldNames lists the names it registers.
func RegisterFields() {
	for _, f := range clientFields {
		phiguard.Register(clientPrefix+f.name, f.class)
	}
}
