package payments

import (
	"context"
	"strconv"

	"newmill-platform/internal/settings"
)

// The keys of the payments settings. The core stores, locks and audits the
// values; this module only declares them and reads them.
const (
	KeyEnabled        = "payments.enabled"
	KeyChargeAttended = "payments.charge_attended"
	KeyLateCancelFee  = "payments.late_cancel_fee_cents"
	KeyNoShowFee      = "payments.no_show_fee_cents"
)

// MaxFeeCents is the largest fee a clinic may set: USD 10,000.00.
const MaxFeeCents = 1000000

// Config is one clinic's payments settings, read from the core.
type Config struct {
	Enabled        bool
	ChargeAttended bool
	LateCancelFee  Money
	NoShowFee      Money
}

// DefaultConfig returns the settings of a clinic that has set nothing:
// payments off, no session charge and both fees USD 0.
func DefaultConfig() Config {
	return Config{LateCancelFee: Dollars(0), NoShowFee: Dollars(0)}
}

// Validate checks s. Its error names the field, never its value.
func (s Config) Validate() error {
	for _, f := range []struct {
		name string
		m    Money
	}{{"late_cancel_fee", s.LateCancelFee}, {"no_show_fee", s.NoShowFee}} {
		if f.m.Currency != USD || f.m.Cents < 0 || f.m.Cents > MaxFeeCents {
			return fieldErr(f.name)
		}
	}
	return nil
}

// Settings declares the payments settings for the core's Settings page, in
// a fixed order. Serverwire registers it with the core.
func Settings() []settings.Def {
	return []settings.Def{
		{
			Key:     KeyEnabled,
			Label:   "Take payments",
			Help:    "Turns the payments module on for this clinic: charges, payments and fees.",
			Kind:    settings.Bool,
			Default: "false",
		},
		{
			Key:     KeyChargeAttended,
			Label:   "Charge the session price when an appointment is attended",
			Help:    "Adds the session price from the clinic's fee schedule to the client's balance when an appointment is marked attended.",
			Kind:    settings.Bool,
			Default: "false",
		},
		{
			Key:     KeyLateCancelFee,
			Label:   "Late cancellation fee (cents)",
			Help:    "Added to the client's balance when an appointment is cancelled inside the cancellation window. 0 means no fee.",
			Kind:    settings.Int,
			Default: "0",
			Min:     0,
			Max:     MaxFeeCents,
		},
		{
			Key:     KeyNoShowFee,
			Label:   "No-show fee (cents)",
			Help:    "Added to the client's balance when a client misses an appointment. 0 means no fee.",
			Kind:    settings.Int,
			Default: "0",
			Min:     0,
			Max:     MaxFeeCents,
		},
	}
}

// LoadConfig reads one clinic's payments settings through the core.
func LoadConfig(ctx context.Context, s *settings.Settings, tenantID string) (Config, error) {
	out := DefaultConfig()
	var err error
	if out.Enabled, err = s.Bool(ctx, tenantID, KeyEnabled); err != nil {
		return Config{}, err
	}
	if out.ChargeAttended, err = s.Bool(ctx, tenantID, KeyChargeAttended); err != nil {
		return Config{}, err
	}
	for _, f := range []struct {
		key string
		dst *Money
	}{{KeyLateCancelFee, &out.LateCancelFee}, {KeyNoShowFee, &out.NoShowFee}} {
		v, err := s.Get(ctx, tenantID, f.key)
		if err != nil {
			return Config{}, err
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return Config{}, settings.ErrInvalid
		}
		*f.dst = Dollars(n)
	}
	return out, nil
}
