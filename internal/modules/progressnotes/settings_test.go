package progressnotes

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/modules/clientrecord/notes"
	"newmill-platform/internal/settings"
)

const synthTenant = "5c5c5c5c-0000-4000-8000-0000000000a1"

func newSettings(t *testing.T, store settings.Store, locks settings.Locks) *settings.Settings {
	t.Helper()
	r := settings.NewRegistry()
	if err := r.Register(Settings()...); err != nil {
		t.Fatalf("Register: %v", err)
	}
	return &settings.Settings{Registry: r, Store: store, Locks: locks}
}

func TestSettingsDeclared(t *testing.T) {
	defs := Settings()
	if len(defs) != 9 {
		t.Fatalf("%d settings", len(defs))
	}
	seen := map[string]bool{}
	for _, d := range defs {
		if !strings.HasPrefix(d.Key, "progress_notes.") || seen[d.Key] {
			t.Errorf("key %q", d.Key)
		}
		seen[d.Key] = true
		if d.Label == "" || d.Help == "" {
			t.Errorf("%s has no label or help", d.Key)
		}
		if _, err := d.Check(d.Default); err != nil {
			t.Errorf("%s default refused: %v", d.Key, err)
		}
	}
	defs[0].Key = "SYNTH"
	if Settings()[0].Key != KeyFormatFree {
		t.Error("Settings shares its slice")
	}
	newSettings(t, settings.NewMemoryStore(), nil)
}

func TestReadValues(t *testing.T) {
	ctx := context.Background()
	store := settings.NewMemoryStore()
	s := newSettings(t, store, nil)
	v, err := ReadValues(ctx, s, synthTenant)
	want := Values{Formats: []string{"free", "soap", "dap", "birp"}, DefaultFormat: "free", SignDueHours: 72,
		AllowDraftDiscard: true, PsychotherapyNotes: true}
	if err != nil || !slices.Equal(v.Formats, want.Formats) || v.DefaultFormat != want.DefaultFormat ||
		v.SignDueHours != 72 || v.RequireAppointment || !v.AllowDraftDiscard || !v.PsychotherapyNotes {
		t.Fatalf("defaults = %+v, %v", v, err)
	}
	put := func(k, val string) {
		if err := s.Set(ctx, synthTenant, k, val, "SYNTH", time.Time{}); err != nil {
			t.Fatalf("Set %s: %v", k, err)
		}
	}
	put(KeyFormatFree, "false")
	put(KeyFormatDAP, "false")
	put(KeyDefaultFormat, "birp")
	put(KeySignDueHours, "24")
	put(KeyRequireAppointment, "true")
	put(KeyAllowDraftDiscard, "false")
	put(KeyPsychotherapyNotes, "false")
	v, err = ReadValues(ctx, s, synthTenant)
	if err != nil || !slices.Equal(v.Formats, []string{"soap", "birp"}) || v.DefaultFormat != "birp" || v.SignDueHours != 24 ||
		!v.RequireAppointment || v.AllowDraftDiscard || v.PsychotherapyNotes {
		t.Fatalf("saved = %+v, %v", v, err)
	}
	put(KeyDefaultFormat, "dap")
	if v, _ := ReadValues(ctx, s, synthTenant); v.DefaultFormat != "soap" {
		t.Errorf("disabled default fell back to %q", v.DefaultFormat)
	}
	put(KeyFormatSOAP, "false")
	put(KeyFormatBIRP, "false")
	if v, _ := ReadValues(ctx, s, synthTenant); !slices.Equal(v.Formats, []string{"free"}) || v.DefaultFormat != "free" {
		t.Errorf("all off = %+v", v)
	}

	// A locked build still reads what is stored, and the defaults.
	locked := newSettings(t, store, settings.Locks{"progress_notes.*"})
	if v, err := ReadValues(ctx, locked, synthTenant); err != nil || v.SignDueHours != 24 {
		t.Errorf("locked = %+v, %v", v, err)
	}
	if err := locked.Set(ctx, synthTenant, KeySignDueHours, "48", "SYNTH", time.Time{}); !errors.Is(err, settings.ErrLocked) {
		t.Errorf("locked Set = %v", err)
	}
	if v, err := ReadValues(ctx, locked, "5c5c5c5c-0000-4000-8000-0000000000a2"); err != nil || v.SignDueHours != 72 {
		t.Errorf("locked defaults = %+v, %v", v, err)
	}
}

type brokenStore struct{ settings.Store }

func (brokenStore) Values(ctx context.Context, tenantID string) (map[string]string, error) {
	return nil, errors.New("SYNTH store down")
}

func TestReadValuesFails(t *testing.T) {
	ctx := context.Background()
	s := newSettings(t, brokenStore{settings.NewMemoryStore()}, nil)
	if v, err := ReadValues(ctx, s, synthTenant); err == nil || v.Formats != nil {
		t.Errorf("ReadValues = %+v, %v", v, err)
	}
	c := Clinic{Settings: s}
	if _, err := c.NoteRules(ctx, synthTenant); err == nil {
		t.Error("NoteRules did not fail")
	}
	if _, err := c.PsychotherapyNotesEnabled(ctx, synthTenant); err == nil {
		t.Error("PsychotherapyNotesEnabled did not fail")
	}
	if _, err := ReadValues(ctx, nil, synthTenant); err == nil {
		t.Error("nil settings read")
	}
}

func TestClinicAdapters(t *testing.T) {
	ctx := context.Background()
	s := newSettings(t, settings.NewMemoryStore(), nil)
	c := Clinic{Settings: s}
	r, err := c.NoteRules(ctx, synthTenant)
	if err != nil || len(r.Formats) != 4 || r.RequireAppointment || !r.AllowDraftDiscard {
		t.Fatalf("NoteRules = %+v, %v", r, err)
	}
	if on, err := c.PsychotherapyNotesEnabled(ctx, synthTenant); err != nil || !on {
		t.Errorf("enabled = %v, %v", on, err)
	}
	_ = s.Set(ctx, synthTenant, KeyFormatFree, "false", "SYNTH", time.Time{})
	_ = s.Set(ctx, synthTenant, KeyPsychotherapyNotes, "false", "SYNTH", time.Time{})
	r, _ = c.NoteRules(ctx, synthTenant)
	if slices.Contains(r.Formats, notes.FormatFree) {
		t.Errorf("free still allowed: %v", r.Formats)
	}
	if on, _ := c.PsychotherapyNotesEnabled(ctx, synthTenant); on {
		t.Error("psychotherapy notes still on")
	}
}
