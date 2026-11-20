package reminders

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/settings"
)

const synthTenant = "00000000-0000-4000-8000-000000000001"

func TestDefaults(t *testing.T) {
	d := Defaults()
	if err := d.Validate(); err != nil {
		t.Fatalf("defaults must validate: %v", err)
	}
	if d.Enabled {
		t.Fatal("reminders must be off by default")
	}
	d.Enabled = true
	if err := d.Validate(); !errors.Is(err, ErrInvalidSettings) {
		t.Fatal("enabled with no sender name must fail")
	}
	d.SenderName = "SYNTH Clinic"
	if err := d.Validate(); err != nil {
		t.Fatalf("enabled with a sender name: %v", err)
	}
}

func TestValidate(t *testing.T) {
	bad := map[string]func(*Config){
		"no channel":        func(c *Config) { c.Channels = nil },
		"unknown channel":   func(c *Config) { c.Channels = []Channel{"fax"} },
		"repeated channel":  func(c *Config) { c.Channels = []Channel{ChannelSMS, ChannelSMS} },
		"no offset":         func(c *Config) { c.Offsets = nil },
		"four offsets":      func(c *Config) { c.Offsets = []time.Duration{time.Hour, 2 * time.Hour, 3 * time.Hour, 4 * time.Hour} },
		"offset too short":  func(c *Config) { c.Offsets = []time.Duration{14 * time.Minute} },
		"offset too long":   func(c *Config) { c.Offsets = []time.Duration{15 * 24 * time.Hour} },
		"repeated offset":   func(c *Config) { c.Offsets = []time.Duration{time.Hour, time.Hour} },
		"quiet start low":   func(c *Config) { c.QuietStart = -1 },
		"quiet end high":    func(c *Config) { c.QuietEnd = 1440 },
		"long sender":       func(c *Config) { c.SenderName = strings.Repeat("S", 41) },
		"control in sender": func(c *Config) { c.SenderName = "SYNTH\tClinic" },
		"braces in sender":  func(c *Config) { c.SenderName = "SYNTH {{date}}" },
		"blank sender on":   func(c *Config) { c.Enabled = true; c.SenderName = "   " },
	}
	for name, mutate := range bad {
		c := Defaults()
		mutate(&c)
		err := c.Validate()
		if !errors.Is(err, ErrInvalidSettings) {
			t.Errorf("%s: err = %v", name, err)
			continue
		}
		if err.Error() != "invalid" {
			t.Errorf("%s: error text %q is not the code", name, err.Error())
		}
	}
	good := Defaults()
	good.Channels = []Channel{ChannelSMS, ChannelEmail}
	good.Offsets = []time.Duration{15 * time.Minute, 14 * 24 * time.Hour, 2 * time.Hour}
	good.QuietStart, good.QuietEnd = 0, 1439
	good.SenderName = strings.Repeat("S", 40)
	if err := good.Validate(); err != nil {
		t.Fatalf("edge values must pass: %v", err)
	}
}

func newSettings(t *testing.T) *settings.Settings {
	t.Helper()
	reg := settings.NewRegistry()
	if err := reg.Register(Settings()...); err != nil {
		t.Fatalf("Settings() must register cleanly: %v", err)
	}
	return &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
}

func TestSettingsDefs(t *testing.T) {
	defs := Settings()
	want := []string{KeyEnabled, KeyChannels, KeyFirstHours, KeySecondHours, KeyQuietStart, KeyQuietEnd, KeySenderName}
	if len(defs) != len(want) {
		t.Fatalf("%d defs, want %d", len(defs), len(want))
	}
	for i, d := range defs {
		if d.Key != want[i] {
			t.Errorf("def %d is %s, want %s", i, d.Key, want[i])
		}
		if d.Module() != "reminders" {
			t.Errorf("%s is not in module reminders", d.Key)
		}
		if _, err := d.Check(d.Default); err != nil {
			t.Errorf("%s: default fails its own check", d.Key)
		}
		if d.Label == "" || d.Help == "" {
			t.Errorf("%s needs a label and help", d.Key)
		}
		if strings.Contains(strings.ToLower(d.Label+d.Help), "diagnos") {
			t.Errorf("%s mentions clinical content", d.Key)
		}
	}
	newSettings(t)
}

func TestLoadDefaults(t *testing.T) {
	s := newSettings(t)
	c, err := Load(context.Background(), s, synthTenant)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c, Defaults()) {
		t.Fatalf("Load with nothing set = %+v, want Defaults()", c)
	}
}

func TestLoadValues(t *testing.T) {
	s := newSettings(t)
	ctx := context.Background()
	set := map[string]string{
		KeyEnabled: "true", KeyChannels: "email_and_sms", KeyFirstHours: "48", KeySecondHours: "2",
		KeyQuietStart: "22", KeyQuietEnd: "7", KeySenderName: "SYNTH Clinic",
	}
	for k, v := range set {
		if err := s.Set(ctx, synthTenant, k, v, "synth-admin", time.Now()); err != nil {
			t.Fatalf("set %s: %v", k, err)
		}
	}
	c, err := Load(ctx, s, synthTenant)
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		Enabled: true, Channels: []Channel{ChannelEmail, ChannelSMS},
		Offsets:    []time.Duration{48 * time.Hour, 2 * time.Hour},
		QuietStart: 22 * 60, QuietEnd: 7 * 60, SenderName: "SYNTH Clinic",
	}
	if !reflect.DeepEqual(c, want) {
		t.Fatalf("Load = %+v, want %+v", c, want)
	}
	other, err := Load(ctx, s, "00000000-0000-4000-8000-000000000002")
	if err != nil || other.Enabled {
		t.Fatal("another clinic must still have defaults")
	}
}

func TestLoadRefusals(t *testing.T) {
	s := newSettings(t)
	ctx := context.Background()
	if err := s.Set(ctx, synthTenant, KeySecondHours, "24", "synth-admin", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(ctx, s, synthTenant); !errors.Is(err, ErrInvalidSettings) {
		t.Fatalf("equal first and second hours: err = %v", err)
	}
	s2 := newSettings(t)
	if err := s2.Set(ctx, synthTenant, KeyEnabled, "true", "synth-admin", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(ctx, s2, synthTenant); !errors.Is(err, ErrInvalidSettings) {
		t.Fatalf("on with no sender name: err = %v", err)
	}
	empty := &settings.Settings{Registry: settings.NewRegistry(), Store: settings.NewMemoryStore()}
	if _, err := Load(ctx, empty, synthTenant); !errors.Is(err, settings.ErrUnknown) {
		t.Fatalf("unregistered keys: err = %v, want the read error", err)
	}
}
