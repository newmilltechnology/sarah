package reminders

import (
	"strings"
	"testing"

	"newmill-platform/internal/notify"
	"newmill-platform/internal/switches"
)

func registry(t *testing.T) *notify.Registry {
	t.Helper()
	r := notify.NewRegistry()
	if err := r.Register(Templates()...); err != nil {
		t.Fatalf("the reminder wording must pass the registry's rules: %v", err)
	}
	return r
}

func TestTemplatesFill(t *testing.T) {
	r := registry(t)
	full := map[string]string{VarSenderName: "SYNTH Office", VarDate: "Tue 24 Nov", VarTime: "3:00 pm"}
	lower := map[string]string{VarSenderName: "SYNTH Office", VarDate: "Tue 24 Nov", VarTime: "3:00 pm", VarStaffName: "SYNTH Staff"}
	cases := []struct {
		c       notify.Channel
		level   switches.Level
		vars    map[string]string
		subject string
		body    string
	}{
		{notify.ChannelEmail, switches.Full, full, "Appointment reminder",
			"Hello,\n\nThis is a reminder from SYNTH Office of your appointment on Tue 24 Nov at 3:00 pm.\n\nReply C to confirm. To cancel or change it, please contact the office.\n"},
		{notify.ChannelEmail, switches.Lower, lower, "Appointment reminder",
			"Hello,\n\nThis is a reminder from SYNTH Office of your appointment with SYNTH Staff on Tue 24 Nov at 3:00 pm.\n\nReply C to confirm. To cancel or change it, please contact the office.\n"},
		{notify.ChannelSMS, switches.Full, lower, "",
			"SYNTH Office: reminder of your appointment Tue 24 Nov at 3:00 pm. Reply C to confirm."},
		{notify.ChannelSMS, switches.Lower, lower, "",
			"SYNTH Office: reminder of your appointment with SYNTH Staff Tue 24 Nov at 3:00 pm. Reply C to confirm."},
		{notify.ChannelSMS, switches.Lower, full, "",
			"SYNTH Office: reminder of your appointment Tue 24 Nov at 3:00 pm. Reply C to confirm."},
	}
	for _, tc := range cases {
		got, err := r.Fill(TemplateID, tc.c, tc.level, tc.vars)
		if err != nil || got.Subject != tc.subject || got.Body != tc.body {
			t.Errorf("%s %s: %q, %v", tc.c, tc.level, got.Body, err)
		}
	}
}

// The longest values still fit one SMS, at both levels.
func TestTemplatesSMSFits(t *testing.T) {
	r := registry(t)
	long := strings.Repeat("S", 64)
	vars := map[string]string{VarSenderName: long, VarDate: long, VarTime: long, VarStaffName: long}
	for _, level := range []switches.Level{switches.Full, switches.Lower} {
		if _, err := r.Fill(TemplateID, notify.ChannelSMS, level, vars); err != nil {
			t.Errorf("%s: %v", level, err)
		}
	}
}
