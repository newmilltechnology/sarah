package property

import (
	"context"
	"testing"
	"time"

	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/settings"
)

func TestSettingsRegisterAndLoad(t *testing.T) {
	reg := settings.NewRegistry()
	if err := reg.Register(Settings()...); err != nil {
		t.Fatalf("Register: %v", err)
	}
	for _, d := range Settings() {
		if d.Module() != "property" {
			t.Errorf("%s is not under property.", d.Key)
		}
	}
	s := &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
	ctx := context.Background()
	cfg, err := LoadConfig(ctx, s, synthTenant)
	if err != nil || cfg != DefaultConfig() {
		t.Fatalf("defaults = %+v, %v; want %+v", cfg, err, DefaultConfig())
	}
	for k, v := range map[string]string{KeyEnabled: "true", KeyRentDueDay: "5", KeyGraceDays: "3", KeyLateFee: "5000",
		KeyReminderDaysBefore: "2", KeyReminderChannel: "sms", KeyLateNotice: "true", KeyTakeCards: "true", KeySenderName: "SYNTH Mill Rentals", KeyKeepDays: "90",
		KeyAfterHoursPhone: "+1 202 555 0199", KeyTimeZone: "UTC"} {
		if err := s.Set(ctx, synthTenant, k, v, "", synthNow); err != nil {
			t.Fatalf("Set %s: %v", k, err)
		}
	}
	cfg, err = LoadConfig(ctx, s, synthTenant)
	want := Config{Enabled: true, RentDueDay: 5, GraceDays: 3, LateFee: payments.Dollars(5000), ReminderDaysBefore: 2,
		ReminderChannel: ChannelSMS, LateNotice: true, TakeCards: true, SenderName: "SYNTH Mill Rentals", KeepDays: 90,
		AfterHoursPhone: "+1 202 555 0199", TimeZone: "UTC"}
	if err != nil || cfg != want {
		t.Errorf("LoadConfig = %+v, %v", cfg, err)
	}
	if err := s.Set(ctx, synthTenant, KeyRentDueDay, "31", "", synthNow); err == nil {
		t.Error("due day 31 accepted")
	}
	locked := &settings.Settings{Registry: reg, Store: settings.NewMemoryStore(), Locks: settings.ParseLocks("property.*")}
	if err := locked.Set(ctx, synthTenant, KeyEnabled, "true", "", synthNow); err != settings.ErrLocked {
		t.Errorf("locked set err = %v", err)
	}
}

// Zone is the named zone, the server's own when unset, and an error for a
// name the computer does not know.
func TestConfigZone(t *testing.T) {
	if z, err := (Config{}).Zone(); err != nil || z != time.Local {
		t.Errorf("unset %v %v", z, err)
	}
	if z, err := (Config{TimeZone: "UTC"}).Zone(); err != nil || z.String() != "UTC" {
		t.Errorf("UTC %v %v", z, err)
	}
	if _, err := (Config{TimeZone: "Not/AZone"}).Zone(); err == nil {
		t.Error("unknown zone loaded")
	}
}
