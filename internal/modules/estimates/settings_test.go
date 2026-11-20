package estimates

import (
	"errors"
	"strings"
	"testing"

	"newmill-platform/internal/settings"
)

func TestSettingsRegister(t *testing.T) {
	defs := Settings()
	if err := settings.NewRegistry().Register(defs...); err != nil {
		t.Fatalf("Register: %v", err)
	}
	for _, d := range defs {
		if !strings.HasPrefix(d.Key, "estimates.") {
			t.Errorf("%s outside the module", d.Key)
		}
		if _, err := d.Check(d.Default); err != nil {
			t.Errorf("%s default fails its own check", d.Key)
		}
	}
}

func TestParseClosedDays(t *testing.T) {
	got, err := ParseClosedDays(" 2026-11-27, 2026-12-24 ")
	if err != nil || len(got) != 2 || got[0] != day(2026, 11, 27) || got[1] != day(2026, 12, 24) {
		t.Errorf("good: %v %v", got, err)
	}
	if got, err := ParseClosedDays("  "); err != nil || got != nil {
		t.Errorf("empty: %v %v", got, err)
	}
	for _, bad := range []string{"2026-11-27,", "2026-11-31", "tomorrow", strings.Repeat("2026-11-27,", 200) + "2026-11-27"} {
		if _, err := ParseClosedDays(bad); !errors.Is(err, ErrClosedDays) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}
