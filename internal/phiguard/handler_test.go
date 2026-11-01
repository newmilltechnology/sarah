package phiguard

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func newAllowLogger(buf *bytes.Buffer) *slog.Logger {
	inner := slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})
	return slog.New(NewAllowHandler(inner,
		"request_id", "action", "outcome", "code",
		"tenant_id", "user_id", "object_type", "object_id",
	))
}

func assertAbsent(t *testing.T, out string, banned ...string) {
	t.Helper()
	for _, s := range banned {
		if strings.Contains(out, s) {
			t.Errorf("output contains %q, which must never appear", s)
		}
	}
}

func assertPresent(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(out, s) {
			t.Errorf("output does not contain %q", s)
		}
	}
}

func TestAllowHandlerDropsDisallowedAttributes(t *testing.T) {
	var buf bytes.Buffer
	lg := newAllowLogger(&buf)
	lg.Info("SYNTH audit event",
		slog.String("request_id", "SYNTH-req-1"),
		slog.String("action", "SYNTH-read"),
		slog.String("outcome", "SYNTH-ok"),
		slog.String("patient_name", "SYNTH Alice Example"),
		slog.String("diagnosis", "SYNTH condition"),
		slog.String("appointment_time", "SYNTH 2030-01-01T10:00Z"),
	)
	out := buf.String()
	assertPresent(t, out,
		"SYNTH audit event",
		"request_id", "SYNTH-req-1",
		"action", "SYNTH-read",
		"outcome", "SYNTH-ok",
	)
	assertAbsent(t, out,
		"SYNTH Alice Example", "patient_name",
		"SYNTH condition", "diagnosis",
		"SYNTH 2030-01-01T10:00Z", "appointment_time",
	)
}

func TestAllowHandlerDropsDisallowedAttributesInsideGroups(t *testing.T) {
	var buf bytes.Buffer
	lg := newAllowLogger(&buf)
	lg.Info("SYNTH grouped event",
		slog.Group("SYNTH_patient",
			slog.String("name", "SYNTH Bob Example"),
			slog.String("diagnosis", "SYNTH condition B"),
		),
		slog.Group("SYNTH_mixed",
			slog.String("appointment_time", "SYNTH 2030-01-02T11:00Z"),
			slog.String("request_id", "SYNTH-req-2"),
		),
	)
	out := buf.String()
	assertPresent(t, out, "SYNTH grouped event")
	assertAbsent(t, out,
		"SYNTH_patient",
		"SYNTH Bob Example", "SYNTH condition B",
		"SYNTH_mixed", "SYNTH 2030-01-02T11:00Z", "SYNTH-req-2",
	)
}

func TestAllowHandlerDropsDisallowedWithAttrs(t *testing.T) {
	var buf bytes.Buffer
	lg := newAllowLogger(&buf).With(
		slog.String("session_token", "SYNTH-token-1"),
		slog.String("user_id", "SYNTH-user-1"),
		slog.Group("SYNTH_secrets", slog.String("totp", "SYNTH-totp-1")),
	)
	lg.Info("SYNTH with-attrs event", "action", "SYNTH-view")
	out := buf.String()
	assertPresent(t, out, "SYNTH with-attrs event", "user_id", "SYNTH-user-1", "action", "SYNTH-view")
	assertAbsent(t, out,
		"session_token", "SYNTH-token-1",
		"SYNTH_secrets", "totp", "SYNTH-totp-1",
	)
}

func TestAllowHandlerDropsAttrsUnderDisallowedWithGroup(t *testing.T) {
	var buf bytes.Buffer
	lg := newAllowLogger(&buf).WithGroup("SYNTH_clinical")
	lg.Info("SYNTH clinical event", "request_id", "SYNTH-req-3", "diagnosis", "SYNTH condition C")
	out := buf.String()
	assertPresent(t, out, "SYNTH clinical event")
	assertAbsent(t, out,
		"SYNTH_clinical",
		"request_id", "SYNTH-req-3",
		"diagnosis", "SYNTH condition C",
	)
}

func TestAllowHandlerKeepsAllowedFullPathInsideGroup(t *testing.T) {
	var buf bytes.Buffer
	inner := slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})
	lg := slog.New(NewAllowHandler(inner, "patient.request_id"))
	lg.Info("SYNTH nested event",
		slog.Group("patient",
			slog.String("request_id", "SYNTH-req-4"),
			slog.String("name", "SYNTH Carol Example"),
		),
	)
	out := buf.String()
	assertPresent(t, out, "patient", "request_id", "SYNTH-req-4")
	assertAbsent(t, out, "SYNTH Carol Example")
}
