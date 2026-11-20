package progressnotes

import (
	"context"
	"errors"
	"slices"
	"strconv"

	"newmill-platform/internal/modules/clientrecord/notes"
	"newmill-platform/internal/modules/progressnotes/psynotes"
	"newmill-platform/internal/settings"
)

// The keys of the progress notes settings. The core stores, locks and audits
// the values; this module only declares them and reads them.
const (
	KeyFormatFree         = "progress_notes.format_free"
	KeyFormatSOAP         = "progress_notes.format_soap"
	KeyFormatDAP          = "progress_notes.format_dap"
	KeyFormatBIRP         = "progress_notes.format_birp"
	KeyDefaultFormat      = "progress_notes.default_format"
	KeySignDueHours       = "progress_notes.sign_due_hours"
	KeyRequireAppointment = "progress_notes.require_appointment"
	KeyAllowDraftDiscard  = "progress_notes.allow_draft_discard"
	KeyPsychotherapyNotes = "progress_notes.psychotherapy_notes"
)

// formatKeys pairs each format with its switch, in display order.
var formatKeys = []struct{ format, key string }{
	{notes.FormatFree, KeyFormatFree},
	{notes.FormatSOAP, KeyFormatSOAP},
	{notes.FormatDAP, KeyFormatDAP},
	{notes.FormatBIRP, KeyFormatBIRP},
}

// Settings declares the progress notes settings for the core's Settings
// page, in a fixed order. Serverwire registers it with the core. Each call
// returns a fresh slice.
func Settings() []settings.Def {
	return []settings.Def{
		{Key: KeyFormatFree, Label: "Free-text notes", Kind: settings.Bool, Default: "true",
			Help: "Clinicians can write progress notes as free text."},
		{Key: KeyFormatSOAP, Label: "SOAP notes", Kind: settings.Bool, Default: "true",
			Help: "Clinicians can write progress notes as SOAP: Subjective, Objective, Assessment, Plan."},
		{Key: KeyFormatDAP, Label: "DAP notes", Kind: settings.Bool, Default: "true",
			Help: "Clinicians can write progress notes as DAP: Data, Assessment, Plan."},
		{Key: KeyFormatBIRP, Label: "BIRP notes", Kind: settings.Bool, Default: "true",
			Help: "Clinicians can write progress notes as BIRP: Behavior, Intervention, Response, Plan."},
		{Key: KeyDefaultFormat, Label: "Default note format", Kind: settings.Choice, Default: notes.FormatFree,
			Choices: []string{notes.FormatFree, notes.FormatSOAP, notes.FormatDAP, notes.FormatBIRP},
			Help:    "The format a new progress note starts in."},
		{Key: KeySignDueHours, Label: "Hours to sign a note", Kind: settings.Int, Default: "72", Min: 1, Max: 720,
			Help: "An unsigned draft shows as overdue this many hours after its session date."},
		{Key: KeyRequireAppointment, Label: "Notes need an appointment", Kind: settings.Bool, Default: "false",
			Help: "A progress note must be linked to an appointment before it can be signed."},
		{Key: KeyAllowDraftDiscard, Label: "Allow discarding drafts", Kind: settings.Bool, Default: "true",
			Help: "An author may discard their own unsigned draft."},
		{Key: KeyPsychotherapyNotes, Label: "Psychotherapy notes", Kind: settings.Bool, Default: "true",
			Help: "Clinicians may keep psychotherapy notes, separate from the record and readable only by their author."},
	}
}

// Values is one clinic's progress notes settings.
type Values struct {
	Formats            []string
	DefaultFormat      string
	SignDueHours       int
	RequireAppointment bool
	AllowDraftDiscard  bool
	PsychotherapyNotes bool
}

// ReadValues reads one clinic's progress notes settings through the core.
// Formats lists the enabled formats in the order free, soap, dap, birp, and
// is ["free"] when none is enabled, so a clinician can always write. A
// default format that is not enabled becomes Formats[0]. Any read error is
// returned with no Values.
func ReadValues(ctx context.Context, s *settings.Settings, tenantID string) (Values, error) {
	if s == nil {
		return Values{}, errors.New("progressnotes: no settings")
	}
	var v Values
	for _, f := range formatKeys {
		on, err := s.Bool(ctx, tenantID, f.key)
		if err != nil {
			return Values{}, err
		}
		if on {
			v.Formats = append(v.Formats, f.format)
		}
	}
	if len(v.Formats) == 0 {
		v.Formats = []string{notes.FormatFree}
	}
	def, err := s.Get(ctx, tenantID, KeyDefaultFormat)
	if err != nil {
		return Values{}, err
	}
	if !slices.Contains(v.Formats, def) {
		def = v.Formats[0]
	}
	v.DefaultFormat = def
	hours, err := s.Get(ctx, tenantID, KeySignDueHours)
	if err != nil {
		return Values{}, err
	}
	if v.SignDueHours, err = strconv.Atoi(hours); err != nil {
		return Values{}, settings.ErrInvalid
	}
	for _, b := range []struct {
		key string
		dst *bool
	}{
		{KeyRequireAppointment, &v.RequireAppointment},
		{KeyAllowDraftDiscard, &v.AllowDraftDiscard},
		{KeyPsychotherapyNotes, &v.PsychotherapyNotes},
	} {
		if *b.dst, err = s.Bool(ctx, tenantID, b.key); err != nil {
			return Values{}, err
		}
	}
	return v, nil
}

// Clinic reads the settings for the notes services: it is a notes.RuleSource
// and a psynotes.Enabled.
type Clinic struct{ Settings *settings.Settings }

var (
	_ notes.RuleSource = Clinic{}
	_ psynotes.Enabled = Clinic{}
)

// NoteRules implements notes.RuleSource.
func (c Clinic) NoteRules(ctx context.Context, tenantID string) (notes.Rules, error) {
	v, err := ReadValues(ctx, c.Settings, tenantID)
	if err != nil {
		return notes.Rules{}, err
	}
	return notes.Rules{Formats: v.Formats, RequireAppointment: v.RequireAppointment, AllowDraftDiscard: v.AllowDraftDiscard}, nil
}

// PsychotherapyNotesEnabled implements psynotes.Enabled.
func (c Clinic) PsychotherapyNotesEnabled(ctx context.Context, tenantID string) (bool, error) {
	if c.Settings == nil {
		return false, errors.New("progressnotes: no settings")
	}
	return c.Settings.Bool(ctx, tenantID, KeyPsychotherapyNotes)
}
