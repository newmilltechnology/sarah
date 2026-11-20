package payments

import (
	"context"
	"errors"
	"testing"

	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/settings"
)

// memPrices is a PriceLookup in memory that counts its lookups.
type memPrices struct {
	prices map[string]Money
	err    error
	calls  int
}

func (m *memPrices) SessionPrice(ctx context.Context, tenantID, typeID string) (Money, bool, error) {
	m.calls++
	if m.err != nil {
		return Money{}, false, m.err
	}
	p, ok := m.prices[tenantID+"/"+typeID]
	return p, ok, nil
}

func outcome(s scheduling.Status) AppointmentOutcome {
	return AppointmentOutcome{
		TenantID: synthTenant, AppointmentID: synthAppt, ClientRef: synthClient,
		TypeID: synthType, Status: s, At: synthAt, Synthetic: true,
	}
}

func onConfig() Config {
	return Config{Enabled: true, ChargeAttended: true, LateCancelFee: Dollars(4000), NoShowFee: Dollars(7500)}
}

func TestFeeForEachStatus(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		status scheduling.Status
		kind   ChargeKind
		cents  int64
		ok     bool
	}{
		{scheduling.Booked, "", 0, false},
		{scheduling.Confirmed, "", 0, false},
		{scheduling.Cancelled, "", 0, false},
		{scheduling.LateCancelled, LateCancelFee, 4000, true},
		{scheduling.NoShow, NoShowFee, 7500, true},
		{scheduling.Attended, SessionFee, 16000, true},
	} {
		prices := &memPrices{prices: map[string]Money{synthTenant + "/" + synthType: Dollars(16000)}}
		c, ok, err := FeeFor(ctx, onConfig(), prices, outcome(tc.status))
		if err != nil || ok != tc.ok {
			t.Errorf("%s: ok = %v, err = %v", tc.status, ok, err)
			continue
		}
		if !ok {
			continue
		}
		if c.Kind != tc.kind || c.Amount != Dollars(tc.cents) {
			t.Errorf("%s: charge %s %v", tc.status, c.Kind, c.Amount)
		}
		if c.TenantID != synthTenant || c.ClientRef != synthClient || c.AppointmentRef != synthAppt ||
			!c.Synthetic || !c.CreatedAt.Equal(synthAt) || c.ID != "" {
			t.Errorf("%s: charge fields %+v", tc.status, c)
		}
		c.ID = synthID
		if err := c.Validate(); err != nil {
			t.Errorf("%s: charge from FeeFor does not validate: %v", tc.status, err)
		}
	}
}

func TestFeeForDisabledAndNoLookups(t *testing.T) {
	ctx := context.Background()
	prices := &memPrices{prices: map[string]Money{synthTenant + "/" + synthType: Dollars(16000)}}
	off := onConfig()
	off.Enabled = false
	for _, s := range []scheduling.Status{scheduling.Attended, scheduling.NoShow, scheduling.LateCancelled} {
		if _, ok, err := FeeFor(ctx, off, prices, outcome(s)); ok || err != nil {
			t.Errorf("disabled %s: ok = %v, err = %v", s, ok, err)
		}
	}
	noAttend := onConfig()
	noAttend.ChargeAttended = false
	if _, ok, err := FeeFor(ctx, noAttend, prices, outcome(scheduling.Attended)); ok || err != nil {
		t.Errorf("charge_attended off: ok = %v, err = %v", ok, err)
	}
	if prices.calls != 0 {
		t.Errorf("price lookups made = %d, want 0", prices.calls)
	}
	if _, _, _ = FeeFor(ctx, onConfig(), prices, outcome(scheduling.NoShow)); prices.calls != 0 {
		t.Errorf("a no-show looked up a price")
	}
}

func TestFeeForPricesAndZero(t *testing.T) {
	ctx := context.Background()
	empty := &memPrices{prices: map[string]Money{}}
	if _, ok, err := FeeFor(ctx, onConfig(), empty, outcome(scheduling.Attended)); ok || err != nil {
		t.Errorf("no price: ok = %v, err = %v", ok, err)
	}
	boom := errors.New("SYNTH lookup failure")
	failing := &memPrices{err: boom}
	if _, ok, err := FeeFor(ctx, onConfig(), failing, outcome(scheduling.Attended)); ok || !errors.Is(err, boom) {
		t.Errorf("lookup error: ok = %v, err = %v", ok, err)
	}
	zeroPrice := &memPrices{prices: map[string]Money{synthTenant + "/" + synthType: Dollars(0)}}
	if _, ok, _ := FeeFor(ctx, onConfig(), zeroPrice, outcome(scheduling.Attended)); ok {
		t.Error("zero price charged")
	}
	zero := onConfig()
	zero.NoShowFee, zero.LateCancelFee = Dollars(0), Dollars(0)
	for _, s := range []scheduling.Status{scheduling.NoShow, scheduling.LateCancelled} {
		if _, ok, _ := FeeFor(ctx, zero, empty, outcome(s)); ok {
			t.Errorf("zero fee charged for %s", s)
		}
	}
}

func TestConfigValidate(t *testing.T) {
	if err := DefaultConfig().Validate(); err != nil {
		t.Fatalf("default: %v", err)
	}
	if err := onConfig().Validate(); err != nil {
		t.Fatalf("on: %v", err)
	}
	for _, tc := range []struct {
		name  string
		edit  func(*Config)
		field string
	}{
		{"negative late", func(c *Config) { c.LateCancelFee = Dollars(-1) }, "late_cancel_fee"},
		{"huge late", func(c *Config) { c.LateCancelFee = Dollars(MaxFeeCents + 1) }, "late_cancel_fee"},
		{"euro no-show", func(c *Config) { c.NoShowFee = Money{Cents: 1, Currency: "EUR"} }, "no_show_fee"},
		{"huge no-show", func(c *Config) { c.NoShowFee = Dollars(MaxFeeCents + 1) }, "no_show_fee"},
	} {
		c := onConfig()
		tc.edit(&c)
		checkFieldErr(t, tc.name, c.Validate(), tc.field)
	}
}

func TestSettingsRegisterAndDefaults(t *testing.T) {
	defs := Settings()
	wantKeys := []string{KeyEnabled, KeyChargeAttended, KeyLateCancelFee, KeyNoShowFee}
	if len(defs) != len(wantKeys) {
		t.Fatalf("Settings() has %d defs", len(defs))
	}
	for i, d := range defs {
		if d.Key != wantKeys[i] || d.Module() != "payments" || d.Help == "" {
			t.Errorf("def %d = %+v", i, d)
		}
		if _, err := d.Check(d.Default); err != nil {
			t.Errorf("%s default fails its own Check", d.Key)
		}
	}
	if err := settings.NewRegistry().Register(defs...); err != nil {
		t.Fatalf("Register: %v", err)
	}
	defs[0].Key = "SYNTH"
	if Settings()[0].Key != KeyEnabled {
		t.Error("Settings() returned a shared slice")
	}
}

func TestLoadConfig(t *testing.T) {
	ctx := context.Background()
	reg := settings.NewRegistry()
	if err := reg.Register(Settings()...); err != nil {
		t.Fatal(err)
	}
	s := &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
	got, err := LoadConfig(ctx, s, synthTenant)
	if err != nil || got != DefaultConfig() {
		t.Fatalf("unset LoadConfig = %+v, %v", got, err)
	}
	for k, v := range map[string]string{
		KeyEnabled: "true", KeyChargeAttended: "true", KeyLateCancelFee: "4000", KeyNoShowFee: "7500",
	} {
		if err := s.Set(ctx, synthTenant, k, v, synthID, synthAt); err != nil {
			t.Fatalf("Set %s: %v", k, err)
		}
	}
	got, err = LoadConfig(ctx, s, synthTenant)
	if err != nil || got != onConfig() {
		t.Fatalf("set LoadConfig = %+v, %v", got, err)
	}
	if other, err := LoadConfig(ctx, s, synthTenant2); err != nil || other != DefaultConfig() {
		t.Errorf("other clinic = %+v, %v", other, err)
	}
	if _, err := LoadConfig(ctx, &settings.Settings{Registry: settings.NewRegistry(), Store: settings.NewMemoryStore()}, synthTenant); !errors.Is(err, settings.ErrUnknown) {
		t.Errorf("unregistered err = %v", err)
	}
}
