package progressnotes

import "newmill-platform/internal/phiguard"

// fieldPrefix starts every field name this module registers with phiguard.
const fieldPrefix = "progress_notes."

// fieldSpec is one field: its name under fieldPrefix and its class. fields is
// the single table behind FieldNames, RegisterFields and Manifest, so the
// three cannot drift apart.
type fieldSpec struct {
	name  string
	class phiguard.Class
}

// fields lists every field of a progress note, then of a psychotherapy note.
// Ids, kinds, states and timestamps are P0; the session date and the linked
// appointment say when the client was seen, P1; a progress note's text is
// clinical, P2; a psychotherapy note's text is P3.
var fields = []fieldSpec{
	{name: "note.id", class: phiguard.P0},
	{name: "note.tenant_id", class: phiguard.P0},
	{name: "note.client_id", class: phiguard.P0},
	{name: "note.author_user_id", class: phiguard.P0},
	{name: "note.kind", class: phiguard.P0},
	{name: "note.amends_note_id", class: phiguard.P0},
	{name: "note.status", class: phiguard.P0},
	{name: "note.format", class: phiguard.P0},
	{name: "note.appointment_id", class: phiguard.P1},
	{name: "note.session_date", class: phiguard.P1},
	{name: "note.body", class: phiguard.P2},
	{name: "note.created_at", class: phiguard.P0},
	{name: "note.updated_at", class: phiguard.P0},
	{name: "note.signed_at", class: phiguard.P0},
	{name: "note.synthetic", class: phiguard.P0},
	{name: "psychotherapy_note.id", class: phiguard.P0},
	{name: "psychotherapy_note.tenant_id", class: phiguard.P0},
	{name: "psychotherapy_note.client_id", class: phiguard.P0},
	{name: "psychotherapy_note.author_user_id", class: phiguard.P0},
	{name: "psychotherapy_note.kind", class: phiguard.P0},
	{name: "psychotherapy_note.amends_note_id", class: phiguard.P0},
	{name: "psychotherapy_note.appointment_id", class: phiguard.P1},
	{name: "psychotherapy_note.session_date", class: phiguard.P1},
	{name: "psychotherapy_note.body", class: phiguard.P3},
	{name: "psychotherapy_note.created_at", class: phiguard.P0},
	{name: "psychotherapy_note.synthetic", class: phiguard.P0},
}

// FieldNames returns every field name, each prefixed with "progress_notes.",
// in declaration order. The caller gets a fresh slice.
func FieldNames() []string {
	names := make([]string, 0, len(fields))
	for _, f := range fields {
		names = append(names, fieldPrefix+f.name)
	}
	return names
}

// RegisterFields records the class of every field with phiguard. It is
// idempotent.
func RegisterFields() {
	for _, f := range fields {
		phiguard.Register(fieldPrefix+f.name, f.class)
	}
}
