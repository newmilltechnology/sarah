// Package progressnotes is the Progress Notes module: the third plug-in
// module of the platform (Work Order 000197).
//
// It owns two kinds of note. Progress notes are clinical PHI (phiguard.P2):
// the chart's session notes, kept by the Client Record module in client_notes
// (migrations 1004 and 1005), which stays insert-only. This module adds
// drafts in its own table, progress_note_drafts (migration 19002), a sign step
// that inserts the final note into client_notes, note formats and a link to
// an appointment. A signed note is final, in Go and in the database; a
// correction is an addendum.
//
// Psychotherapy notes are phiguard.P3: a clinician's notes on a private
// counselling session, kept apart from the rest of the record. Only their
// author can read them, and only while a clinician on the client's care team
// (the core decision's rule i). Each one is sealed with its own data key, the
// data key sealed with the field key, and they are never part of an export of
// the general record (package psynotes).
//
// The module's clinic settings are declared in settings.go for the core's
// Settings page.
package progressnotes

// The identity of this module, as the manifest reports it.
const (
	ModuleName    = "progress_notes"
	ModuleVersion = "0.1.0"
	ModuleOwner   = "New Mill Technology"
)
