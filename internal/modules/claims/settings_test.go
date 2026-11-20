package claims

import (
	"context"
	"testing"
	"time"

	"newmill-platform/internal/settings"
)

func TestSettingsRegisterAndDefaults(t *testing.T) {
	reg := settings.NewRegistry()
	if err := reg.Register(Settings()...); err != nil {
		t.Fatalf("Register: %v", err)
	}
	for _, d := range Settings() {
		if d.Module() != "claims" {
			t.Errorf("%q is not under claims.", d.Key)
		}
		if _, err := d.Check(d.Default); err != nil {
			t.Errorf("%q default fails its own check", d.Key)
		}
	}
	s := &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
	ctx := context.Background()
	const tenant = "5e000000-0000-4000-8000-000000000001"
	on, err := s.Bool(ctx, tenant, SettingEnabled)
	if err != nil || on {
		t.Fatalf("enabled default = %v, %v; want off", on, err)
	}
	ch, err := s.Get(ctx, tenant, SettingClearinghouse)
	if err != nil || ch != ClearinghouseFake {
		t.Fatalf("clearinghouse default = %q, %v", ch, err)
	}
	if err := s.Set(ctx, tenant, SettingEnabled, "true", "SYNTH-admin", time.Now()); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if on, _ := s.Bool(ctx, tenant, SettingEnabled); !on {
		t.Fatal("enabled not on after Set")
	}
	if err := s.Set(ctx, tenant, SettingClearinghouse, "SYNTH-real-vendor", "SYNTH-admin", time.Now()); err == nil {
		t.Fatal("a clearinghouse other than fake was accepted")
	}
}
