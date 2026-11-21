package notify

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

func fullVars() map[string]string {
	return map[string]string{VarSenderName: "SYNTH Clinic", VarDate: "Tue 24 Nov", VarTime: "3:00 pm"}
}

func lowerVars() map[string]string {
	v := fullVars()
	v[VarClinicianName] = "SYNTH Clinician"
	return v
}

func TestFillTexts(t *testing.T) {
	cases := []struct {
		c       Channel
		level   switches.Level
		vars    map[string]string
		subject string
		body    string
	}{
		{ChannelEmail, switches.Full, fullVars(), "Appointment reminder",
			"Hello,\n\nThis is a reminder from SYNTH Clinic of your appointment on Tue 24 Nov at 3:00 pm.\n\nReply C to confirm. To cancel or change it, please contact the office.\n"},
		{ChannelEmail, switches.Lower, lowerVars(), "Appointment reminder",
			"Hello,\n\nThis is a reminder from SYNTH Clinic of your appointment with SYNTH Clinician on Tue 24 Nov at 3:00 pm.\n\nReply C to confirm. To cancel or change it, please contact the office.\n"},
		{ChannelSMS, switches.Full, fullVars(), "",
			"SYNTH Clinic: reminder of your appointment Tue 24 Nov at 3:00 pm. Reply C to confirm."},
		{ChannelSMS, switches.Lower, lowerVars(), "",
			"SYNTH Clinic: reminder of your appointment with SYNTH Clinician Tue 24 Nov at 3:00 pm. Reply C to confirm."},
	}
	for _, tc := range cases {
		r, err := Fill(TemplateAppointmentReminder, tc.c, tc.level, tc.vars)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.c, tc.level, err)
		}
		if r.Subject != tc.subject || r.Body != tc.body {
			t.Errorf("%s %s rendered wrong text", tc.c, tc.level)
		}
	}
}

func TestFillRefusals(t *testing.T) {
	long := strings.Repeat("S", 64)
	cases := []struct {
		name  string
		id    TemplateID
		c     Channel
		level switches.Level
		vars  map[string]string
		want  error
	}{
		{"clinician at full", TemplateAppointmentReminder, ChannelSMS, switches.Full, lowerVars(), ErrVarNotAllowed},
		{"unknown var", TemplateAppointmentReminder, ChannelEmail, switches.Full, func() map[string]string { v := fullVars(); v["reason"] = "SYNTH"; return v }(), ErrVarNotAllowed},
		{"missing date", TemplateAppointmentReminder, ChannelEmail, switches.Full, func() map[string]string { v := fullVars(); delete(v, VarDate); return v }(), ErrMissingVar},
		{"empty time", TemplateAppointmentReminder, ChannelEmail, switches.Full, func() map[string]string { v := fullVars(); v[VarTime] = ""; return v }(), ErrMissingVar},
		{"placeholder in value", TemplateAppointmentReminder, ChannelEmail, switches.Full, func() map[string]string { v := fullVars(); v[VarDate] = "{{time}}"; return v }(), ErrBadValue},
		{"newline in value", TemplateAppointmentReminder, ChannelSMS, switches.Full, func() map[string]string { v := fullVars(); v[VarSenderName] = "SYNTH\nClinic"; return v }(), ErrBadValue},
		{"value too long", TemplateAppointmentReminder, ChannelSMS, switches.Full, func() map[string]string { v := fullVars(); v[VarSenderName] = long + "S"; return v }(), ErrBadValue},
		{"unknown template", "intake.form", ChannelSMS, switches.Full, fullVars(), ErrUnknownTemplate},
		{"unknown channel", TemplateAppointmentReminder, "fax", switches.Full, fullVars(), ErrUnknownTemplate},
		{"unknown level", TemplateAppointmentReminder, ChannelSMS, switches.Level(7), fullVars(), ErrUnknownTemplate},
	}
	for _, tc := range cases {
		_, err := Fill(tc.id, tc.c, tc.level, tc.vars)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
			continue
		}
		var ce *phiguard.ClientError
		if !errors.As(err, &ce) || ce.Code != phiguard.ErrInvalid {
			t.Errorf("%s: not an invalid-code client error", tc.name)
		}
		for k, v := range tc.vars {
			if strings.Contains(err.Error(), k) || (v != "" && strings.Contains(err.Error(), v)) {
				t.Errorf("%s: error text names a placeholder or value", tc.name)
			}
		}
	}
}

// TestSMSTooLong uses a test-only text, since no shipped text can pass 320
// characters with values of at most 64: the check is a guard for later texts.
func TestSMSTooLong(t *testing.T) {
	key := textKey{"test.long", ChannelSMS, switches.Full}
	texts[key] = text{body: strings.Repeat("{{date}} ", 6)}
	defer delete(texts, key)
	_, err := Fill("test.long", ChannelSMS, switches.Full, map[string]string{VarDate: strings.Repeat("S", 60)})
	if !errors.Is(err, ErrTooLong) {
		t.Fatalf("err = %v, want ErrTooLong", err)
	}
}

func TestFullSMSCannotOverflow(t *testing.T) {
	long := strings.Repeat("S", 64)
	if _, err := Fill(TemplateAppointmentReminder, ChannelSMS, switches.Full,
		map[string]string{VarSenderName: long, VarDate: long, VarTime: long}); err != nil {
		t.Fatalf("the longest Full SMS must still fit: %v", err)
	}
}

// TestPlaceholdersClassed walks every text, so a later edit that adds a
// placeholder without a class, or one above P1, fails here.
func TestPlaceholdersClassed(t *testing.T) {
	for k, tx := range texts {
		for name := range placeholders(tx.subject + tx.body) {
			class, ok := placeholderClass[name]
			if !ok {
				t.Errorf("%s %s %s: placeholder %q has no class", k.id, k.channel, k.level, name)
			}
			if class > phiguard.P1 {
				t.Errorf("placeholder %q is %s; nothing above P1 may be sent", name, class)
			}
			if k.level == switches.Full && name == VarClinicianName {
				t.Errorf("%s %s: clinician_name at Full breaks the minimum-content rule", k.id, k.channel)
			}
		}
		if k.channel == ChannelSMS && tx.subject != "" {
			t.Errorf("%s: an SMS text has a subject", k.id)
		}
	}
	for name, class := range placeholderClass {
		if class > phiguard.P1 {
			t.Errorf("class table holds %q at %s", name, class)
		}
	}
}

func TestRenderedNeverPrintsPHI(t *testing.T) {
	r, err := Fill(TemplateAppointmentReminder, ChannelEmail, switches.Full, fullVars())
	if err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"%v", "%+v", "%s", "%#v"} {
		out := fmt.Sprintf(verb, r)
		if strings.Contains(out, "SYNTH Clinic") || strings.Contains(out, "Tue 24 Nov") {
			t.Errorf("%s of Rendered shows its text", verb)
		}
	}
}

func TestSubstituteOnePass(t *testing.T) {
	got := substitute("a {{x}} b", map[string]string{"x": "{{y}}", "y": "no"})
	if got != "a {{y}} b" {
		t.Fatalf("substitute rescanned a value: %q", got)
	}
}

func TestRentNotices(t *testing.T) {
	vars := map[string]string{VarSenderName: "SYNTH Properties", VarDate: "Tue 1 Dec"}
	for _, id := range []TemplateID{TemplatePropertyRentDue, TemplatePropertyRentLate} {
		for _, c := range []Channel{ChannelEmail, ChannelSMS} {
			for _, level := range []switches.Level{switches.Full, switches.Lower} {
				r, err := Fill(id, c, level, vars)
				if err != nil {
					t.Fatalf("%s %s %v: %v", id, c, level, err)
				}
				if !strings.Contains(r.Body, "SYNTH Properties") || !strings.Contains(r.Body, "Tue 1 Dec") || strings.Contains(r.Body, "{{") {
					t.Errorf("%s %s %v body not filled", id, c, level)
				}
				if (c == ChannelEmail) != (r.Subject != "") {
					t.Errorf("%s %s %v subject = %q", id, c, level, r.Subject)
				}
				extra := map[string]string{VarSenderName: "SYNTH Properties", VarDate: "Tue 1 Dec", VarTime: "3:00 pm"}
				if _, err := Fill(id, c, level, extra); !errors.Is(err, ErrVarNotAllowed) {
					t.Errorf("%s %s %v took a time: %v", id, c, level, err)
				}
			}
		}
	}
	r, _ := Fill(TemplatePropertyRentLate, ChannelEmail, switches.Full, vars)
	if want := "Hello,\n\nThis is a reminder from SYNTH Properties that rent due on Tue 1 Dec has not been received.\n\nTo pay or ask about it, please contact the office.\n"; r.Body != want {
		t.Errorf("rent late email = %q", r.Body)
	}
}

func TestEntryNoticeAndEmergencyAlert(t *testing.T) {
	vars := map[string]string{VarSenderName: "SYNTH Properties", VarDate: "Tue 1 Dec", VarTime: "10:00 am"}
	for _, id := range []TemplateID{TemplatePropertyEntryNotice, TemplatePropertyEmergencyAlert} {
		for _, c := range []Channel{ChannelEmail, ChannelSMS} {
			for _, level := range []switches.Level{switches.Full, switches.Lower} {
				r, err := Fill(id, c, level, vars)
				if err != nil || !strings.Contains(r.Body, "Tue 1 Dec") || !strings.Contains(r.Body, "10:00 am") || strings.Contains(r.Body, "{{") {
					t.Fatalf("%s %s %v: %v", id, c, level, err)
				}
				extra := map[string]string{VarSenderName: "x", VarDate: "y", VarTime: "z", VarClinicianName: "SYNTH"}
				if _, err := Fill(id, c, level, extra); !errors.Is(err, ErrVarNotAllowed) {
					t.Errorf("%s took a name: %v", id, err)
				}
			}
		}
	}
}
