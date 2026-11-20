package progressnotes

import "newmill-platform/internal/phiguard"

// The events this module emits. Each carries ids only.
const (
	EventNoteDrafted              = "progress_note.drafted"
	EventNoteSigned               = "progress_note.signed"
	EventAddendumSigned           = "progress_note.addendum_signed"
	EventPsychotherapyNoteWritten = "psychotherapy_note.written"
	tableDrafts                   = "progress_note_drafts"
	tablePsychotherapyNotes       = "psychotherapy_notes"
)

// ManifestField is one field of the module in the manifest.
type ManifestField struct {
	Name  string
	Class phiguard.Class
}

// ModuleManifest is what this module declares about itself.
type ModuleManifest struct {
	Name    string
	Version string
	Owner   string
	Fields  []ManifestField
	Events  []string
	// OwnedTables lists the tables this module owns. Signed progress notes
	// stay in client_notes, which the Client Record module owns; this module
	// only inserts into it.
	OwnedTables []string
	// RecordExportExcluded lists the tables an export of the general record
	// must never include.
	RecordExportExcluded []string
	OutsideServices      []string
}

// Manifest returns the manifest of the Progress Notes module. Its fields come
// from the table RegisterFields registers. The caller gets fresh slices.
func Manifest() ModuleManifest {
	m := ModuleManifest{
		Name:                 ModuleName,
		Version:              ModuleVersion,
		Owner:                ModuleOwner,
		Fields:               make([]ManifestField, 0, len(fields)),
		Events:               []string{EventNoteDrafted, EventNoteSigned, EventAddendumSigned, EventPsychotherapyNoteWritten},
		OwnedTables:          []string{tableDrafts, tablePsychotherapyNotes},
		RecordExportExcluded: []string{tablePsychotherapyNotes},
		OutsideServices:      []string{},
	}
	for _, f := range fields {
		m.Fields = append(m.Fields, ManifestField{Name: fieldPrefix + f.name, Class: f.class})
	}
	return m
}
