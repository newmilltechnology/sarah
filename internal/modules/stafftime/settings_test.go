package stafftime

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/settings"
)

func newSettings(t *testing.T, withZone bool) *settings.Settings {
	t.Helper()
	reg := settings.NewRegistry()
	if err := reg.Register(Settings()...); err != nil {
		t.Fatal(err)
	}
	if withZone {
		if err := reg.Register(settings.CoreDefs()...); err != nil {
			t.Fatal(err)
		}
	}
	return &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
}

func TestLoadConfigDefaults(t *testing.T) {
	s := newSettings(t, false)
	c, err := LoadConfig(context.Background(), s, "SYNTH-tenant")
	if err != nil || c.Pay != Biweekly || FormatDate(c.Anchor) != "2026-01-04" || c.Workweek != time.Sunday ||
		c.OvertimeWeekly != 2400 || c.Loc != time.Local {
		t.Fatalf("defaults: %+v %v", c, err)
	}
}

func TestLoadConfigValues(t *testing.T) {
	ctx := context.Background()
	s := newSettings(t, true)
	at := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)
	for k, v := range map[string]string{KeyPayPeriod: "weekly", KeyWorkweekStart: "monday", KeyOvertimeWeekly: "0", settings.CoreTimeZone: "America/Chicago"} {
		if err := s.Set(ctx, "SYNTH-tenant", k, v, "", at); err != nil {
			t.Fatalf("set %s: %v", k, err)
		}
	}
	c, err := LoadConfig(ctx, s, "SYNTH-tenant")
	if err != nil || c.Pay != Weekly || c.Workweek != time.Monday || c.OvertimeWeekly != 0 || c.Loc.String() != "America/Chicago" {
		t.Fatalf("values: %+v %v", c, err)
	}
	bad := newSettings(t, true)
	if err := bad.Set(ctx, "SYNTH-tenant", KeyPeriodAnchor, "SYNTH", "", at); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(ctx, bad, "SYNTH-tenant"); !errors.Is(err, ErrBadConfig) {
		t.Fatalf("bad anchor: %v", err)
	}
	// An empty core zone is the server's own.
	empty := newSettings(t, true)
	if c, err := LoadConfig(ctx, empty, "SYNTH-tenant"); err != nil || c.Loc != time.Local {
		t.Fatalf("empty zone: %v %v", c.Loc, err)
	}
}
