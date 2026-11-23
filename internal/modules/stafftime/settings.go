package stafftime

import (
	"context"
	"errors"
	"strconv"
	"time"

	"newmill-platform/internal/settings"
)

// The keys of the staff time settings. The core stores, locks and audits
// the values; this module declares and reads them. There is no on/off
// setting: a build that names the module has it.
const (
	KeyPayPeriod      = "stafftime.pay_period"
	KeyPeriodAnchor   = "stafftime.period_anchor"
	KeyWorkweekStart  = "stafftime.workweek_start"
	KeyOvertimeWeekly = "stafftime.overtime_weekly_minutes"

	// KeyTimeZone is the core's business time zone, an IANA name; empty
	// means the server's own zone (R: core, 2026-11-23).
	KeyTimeZone = "core.time_zone"
)

var weekdays = []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}

// Settings declares the staff time settings, in a fixed order.
func Settings() []settings.Def {
	return []settings.Def{
		{Key: KeyPayPeriod, Label: "Pay period", Help: "How pay periods are cut: every week, every two weeks, or twice a month (1st to 15th, 16th to the month's end).",
			Kind: settings.Choice, Choices: []string{string(Weekly), string(Biweekly), string(Semimonthly)}, Default: string(Biweekly)},
		{Key: KeyPeriodAnchor, Label: "A date that starts a pay period", Help: "For weekly and two-week periods: any date one period starts on, as YYYY-MM-DD.",
			Kind: settings.Text, Default: "2026-01-04"},
		{Key: KeyWorkweekStart, Label: "Workweek starts on", Help: "The day each workweek begins, for counting overtime.",
			Kind: settings.Choice, Choices: weekdays, Default: "sunday"},
		{Key: KeyOvertimeWeekly, Label: "Overtime after (minutes a week)", Help: "Minutes in a workweek after which time is overtime. 2400 is 40 hours. 0 means no overtime split.",
			Kind: settings.Int, Default: "2400", Min: 0, Max: MaxOvertimeWeek},
	}
}

// ErrBadConfig is returned when a saved setting cannot be read.
var ErrBadConfig = errors.New("stafftime: settings cannot be read")

// LoadConfig reads one business's staff time settings through the core.
// While the core has not declared core.time_zone the server's zone is used.
func LoadConfig(ctx context.Context, s *settings.Settings, tenantID string) (Config, error) {
	var c Config
	get := func(k string) (string, error) { return s.Get(ctx, tenantID, k) }
	v, err := get(KeyPayPeriod)
	if err != nil {
		return c, err
	}
	c.Pay = PayPeriod(v)
	if v, err = get(KeyPeriodAnchor); err != nil {
		return c, err
	}
	var ok bool
	if c.Anchor, ok = ParseDate(v); !ok {
		return c, ErrBadConfig
	}
	if v, err = get(KeyWorkweekStart); err != nil {
		return c, err
	}
	c.Workweek = -1
	for i, d := range weekdays {
		if d == v {
			c.Workweek = time.Weekday(i)
		}
	}
	if c.Workweek < 0 {
		return c, ErrBadConfig
	}
	if v, err = get(KeyOvertimeWeekly); err != nil {
		return c, err
	}
	if c.OvertimeWeekly, err = strconv.Atoi(v); err != nil || c.OvertimeWeekly < 0 || c.OvertimeWeekly > MaxOvertimeWeek {
		return c, ErrBadConfig
	}
	c.Loc = time.Local
	tz, err := get(KeyTimeZone)
	switch {
	case errors.Is(err, settings.ErrUnknown):
	case err != nil:
		return c, err
	case tz != "":
		if c.Loc, err = time.LoadLocation(tz); err != nil {
			return c, ErrBadConfig
		}
	}
	return c, nil
}
