package progressnotes

import (
	"slices"
	"strings"
	"testing"

	"newmill-platform/internal/phiguard"
)

func TestFieldsRegisteredWithClasses(t *testing.T) {
	RegisterFields()
	names := FieldNames()
	if len(names) != len(fields) {
		t.Fatalf("FieldNames has %d names, want %d", len(names), len(fields))
	}
	seen := map[string]bool{}
	for _, n := range names {
		if !strings.HasPrefix(n, "progress_notes.") {
			t.Errorf("%s lacks the module prefix", n)
		}
		if seen[n] {
			t.Errorf("%s declared twice", n)
		}
		seen[n] = true
		if _, ok := phiguard.ClassOf(n); !ok {
			t.Errorf("%s not registered", n)
		}
	}
	for field, want := range map[string]phiguard.Class{
		"progress_notes.note.body":               phiguard.P2,
		"progress_notes.psychotherapy_note.body": phiguard.P3,
		"progress_notes.note.session_date":       phiguard.P1,
		"progress_notes.note.id":                 phiguard.P0,
	} {
		if got := phiguard.MustClass(field); got != want {
			t.Errorf("%s is %v, want %v", field, got, want)
		}
	}
}

func TestManifest(t *testing.T) {
	m := Manifest()
	if m.Name != "progress_notes" || m.Version == "" || m.Owner == "" {
		t.Fatalf("identity = %q %q %q", m.Name, m.Version, m.Owner)
	}
	if len(m.Fields) != len(fields) {
		t.Fatalf("manifest lists %d fields, want %d", len(m.Fields), len(fields))
	}
	for i, f := range m.Fields {
		if f.Name != FieldNames()[i] || f.Class != fields[i].class {
			t.Errorf("field %d = %v", i, f)
		}
	}
	wantEvents := []string{"progress_note.drafted", "progress_note.signed", "progress_note.addendum_signed", "psychotherapy_note.written"}
	if !slices.Equal(m.Events, wantEvents) {
		t.Errorf("events = %v", m.Events)
	}
	if !slices.Equal(m.OwnedTables, []string{"progress_note_drafts", "psychotherapy_notes"}) {
		t.Errorf("owned tables = %v", m.OwnedTables)
	}
	if !slices.Equal(m.RecordExportExcluded, []string{"psychotherapy_notes"}) {
		t.Errorf("record export excluded = %v", m.RecordExportExcluded)
	}
	if len(m.OutsideServices) != 0 {
		t.Errorf("outside services = %v", m.OutsideServices)
	}
	m.Events[0] = "changed"
	if Manifest().Events[0] == "changed" {
		t.Error("Manifest shares its slices")
	}
}
