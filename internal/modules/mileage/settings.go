package mileage

import (
	"context"
	"errors"
	"strconv"
	"time"

	"newmill-platform/internal/settings"
)

// The keys of the mileage settings. The core stores, locks and audits the
// values; this module declares and reads them.
const (
	KeyUnit         = "mileage.unit"
	KeyRate         = "mileage.rate_thousandths"
	KeyCommute      = "mileage.daily_commute"
	KeyPayPeriod    = "mileage.pay_period"
	KeyPeriodAnchor = "mileage.period_anchor"
)

// Units and pay periods.
const (
	UnitKm = "km"
	UnitMi = "mi"

	Weekly      = "weekly"
	Biweekly    = "biweekly"
	Semimonthly = "semimonthly"
)

// Settings declares the mileage settings, in a fixed order.
func Settings() []settings.Def {
	return []settings.Def{
		{Key: KeyUnit, Label: "Distance unit", Help: "Kilometres or miles, for every trip.",
			Kind: settings.Choice, Choices: []string{UnitKm, UnitMi}, Default: UnitKm},
		{Key: KeyRate, Label: "Rate per unit, in thousandths", Help: "What one kilometre or mile is paid, in thousandths of the currency: 600 is 0.60.",
			Kind: settings.Int, Default: "0", Min: 0, Max: 100000},
		{Key: KeyCommute, Label: "Daily commute not paid", Help: "The first this many kilometres or miles a person drives each workday are their normal commute and are not paid. 0 pays every trip in full.",
			Kind: settings.Int, Default: "0", Min: 0, Max: 1000},
		{Key: KeyPayPeriod, Label: "Mileage pay period", Help: "Every week, every two weeks, or twice a month (1st to 15th, 16th to the month's end).",
			Kind: settings.Choice, Choices: []string{Weekly, Biweekly, Semimonthly}, Default: Biweekly},
		{Key: KeyPeriodAnchor, Label: "A date that starts a mileage pay period", Help: "For weekly and two-week periods: any date one period starts on, as YYYY-MM-DD.",
			Kind: settings.Text, Default: "2026-01-04"},
	}
}

// Config is one business's mileage settings.
type Config struct {
	Unit string
	// Rate is thousandths of the currency per unit.
	Rate int
	// Commute is whole units a day not paid.
	Commute int
	Pay     string
	Anchor  time.Time
	Loc     *time.Location
}

// ErrBadConfig is returned when a saved setting cannot be read.
var ErrBadConfig = errors.New("mileage: settings cannot be read")

// LoadConfig reads one business's mileage settings and its time zone
// through the core.
func LoadConfig(ctx context.Context, s *settings.Settings, tenantID string) (Config, error) {
	var c Config
	get := func(k string) (string, error) { return s.Get(ctx, tenantID, k) }
	var err error
	if c.Unit, err = get(KeyUnit); err != nil {
		return c, err
	}
	if c.Pay, err = get(KeyPayPeriod); err != nil {
		return c, err
	}
	for k, dst := range map[string]*int{KeyRate: &c.Rate, KeyCommute: &c.Commute} {
		v, err := get(k)
		if err != nil {
			return c, err
		}
		if *dst, err = strconv.Atoi(v); err != nil || *dst < 0 {
			return c, ErrBadConfig
		}
	}
	v, err := get(KeyPeriodAnchor)
	if err != nil {
		return c, err
	}
	var ok bool
	if c.Anchor, ok = parseDate(v); !ok {
		return c, ErrBadConfig
	}
	c.Loc, err = s.Location(ctx, tenantID)
	switch {
	case errors.Is(err, settings.ErrUnknown):
		c.Loc = time.Local
	case err != nil:
		return c, err
	}
	return c, nil
}

const dateLayout = "2006-01-02"

func parseDate(s string) (time.Time, bool) {
	t, err := time.Parse(dateLayout, s)
	if err != nil || t.Format(dateLayout) != s {
		return time.Time{}, false
	}
	return t, true
}

func floorDiv(a, b int) int {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

// PeriodFor is the pay period that holds date (midnight UTC).
func (c Config) PeriodFor(date time.Time) Period {
	f := func(a, b time.Time) Period { return Period{Start: a.Format(dateLayout), End: b.Format(dateLayout)} }
	switch c.Pay {
	case Semimonthly:
		y, m, d := date.Date()
		if d <= 15 {
			return f(time.Date(y, m, 1, 0, 0, 0, 0, time.UTC), time.Date(y, m, 15, 0, 0, 0, 0, time.UTC))
		}
		return f(time.Date(y, m, 16, 0, 0, 0, 0, time.UTC), time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC))
	}
	n := 14
	if c.Pay == Weekly {
		n = 7
	}
	k := floorDiv(int(date.Sub(c.Anchor).Hours()/24), n)
	start := c.Anchor.AddDate(0, 0, k*n)
	return f(start, start.AddDate(0, 0, n-1))
}

// periodOf checks that start begins a pay period and returns it.
func (c Config) periodOf(start string) (Period, bool) {
	d, ok := parseDate(start)
	if !ok {
		return Period{}, false
	}
	p := c.PeriodFor(d)
	return p, p.Start == start
}

// Amount is tenths of a unit at rate thousandths per unit, in thousandths
// of the currency, rounded half up to a whole cent (ten thousandths).
func Amount(tenths, rate int) int {
	// tenths/10 units * rate thousandths = tenths*rate/10 thousandths.
	return (tenths*rate + 50) / 100 * 10
}
