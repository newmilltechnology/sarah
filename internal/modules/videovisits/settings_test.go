package videovisits

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/settings"
)

const settingsTenant = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"

func TestSettingsRegister(t *testing.T) {
	r := settings.NewRegistry()
	if err := r.Register(Settings()...); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := r.Register(Settings()...); !errors.Is(err, settings.ErrBadDef) {
		t.Fatalf("second Register: %v, want ErrBadDef", err)
	}
	defs := Settings()
	if len(defs) != 3 {
		t.Fatalf("%d settings, want 3", len(defs))
	}
	for _, d := range defs {
		if !strings.HasPrefix(d.Key, "videovisits.") {
			t.Errorf("key %q is not this module's", d.Key)
		}
		if _, err := d.Check(d.Default); err != nil {
			t.Errorf("%s: default fails its own check", d.Key)
		}
	}
	defs[0].Key = "changed"
	if Settings()[0].Key != KeyEnabled {
		t.Error("Settings is not a fresh slice")
	}
}

func TestOpenEarly(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		stored string
		want   time.Duration
	}{
		{"", 15 * time.Minute}, // unset
		{"0", 0},
		{"60", 60 * time.Minute},
		{"61", 15 * time.Minute},
		{"abc", 15 * time.Minute},
	}
	for _, c := range cases {
		r := settings.NewRegistry()
		if err := r.Register(Settings()...); err != nil {
			t.Fatalf("Register: %v", err)
		}
		store := settings.NewMemoryStore()
		if c.stored != "" {
			if err := store.Put(ctx, settingsTenant, KeyOpenEarly, c.stored, "SYNTH-admin", time.Now()); err != nil {
				t.Fatalf("Put: %v", err)
			}
		}
		s := &settings.Settings{Registry: r, Store: store}
		got, err := OpenEarly(ctx, s, settingsTenant)
		if err != nil || got != c.want {
			t.Errorf("stored %q: OpenEarly = %v, %v; want %v", c.stored, got, err, c.want)
		}
	}
}

func TestOpenEarlyUnregistered(t *testing.T) {
	s := &settings.Settings{Registry: settings.NewRegistry(), Store: settings.NewMemoryStore()}
	got, err := OpenEarly(context.Background(), s, settingsTenant)
	if !errors.Is(err, settings.ErrUnknown) || got != DefaultEarly {
		t.Fatalf("OpenEarly = %v, %v; want DefaultEarly, ErrUnknown", got, err)
	}
}
