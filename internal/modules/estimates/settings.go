package estimates

import (
	"errors"
	"strings"

	"newmill-platform/internal/modules/estimates/estapi"
	"newmill-platform/internal/settings"
)

// Setting keys. The core stores, locks and audits them; this module only
// declares and reads them.
const (
	SettingEnabled          = "estimates.enabled"
	SettingFlagDueOnBooking = "estimates.flag_due_on_booking"
	SettingFederalHolidays  = "estimates.federal_holidays"
	SettingClosedDays       = "estimates.closed_days"
	SettingDefaultPOS       = "estimates.default_pos"
	SettingFrontDeskIssue   = "estimates.front_desk_may_issue"
)

// Settings declares the module's clinic settings for the core's Settings
// page.
func Settings() []settings.Def {
	return []settings.Def{
		{Key: SettingEnabled, Kind: settings.Bool, Default: "true",
			Label: "Good Faith Estimates and superbills",
			Help:  "Turn the estimates and superbills tools on for this clinic."},
		{Key: SettingFlagDueOnBooking, Kind: settings.Bool, Default: "true",
			Label: "Flag estimates due when a self-pay session is booked",
			Help:  "Adds the session to the Estimates due list with its deadline. Nothing is sent or issued automatically."},
		{Key: SettingFederalHolidays, Kind: settings.Bool, Default: "true",
			Label: "Count US federal holidays as closed days",
			Help:  "Used to count business days for estimate deadlines."},
		{Key: SettingClosedDays, Kind: settings.Text, Default: "",
			Label: "Other closed days",
			Help:  "Dates the clinic is closed, as YYYY-MM-DD separated by commas. Used to count business days."},
		{Key: SettingDefaultPOS, Kind: settings.Choice, Default: "11", Choices: []string{"11", "10", "02"},
			Label: "Default place of service",
			Help:  "11 office; 10 telehealth in the client's home; 02 telehealth elsewhere."},
		{Key: SettingFrontDeskIssue, Kind: settings.Bool, Default: "true",
			Label: "Front desk may issue estimates",
			Help:  "Front desk never sees diagnosis codes either way."},
	}
}

// ErrClosedDays is returned by ParseClosedDays for a value it cannot read.
var ErrClosedDays = errors.New("estimates: closed days must be YYYY-MM-DD dates separated by commas, at most 200")

// ParseClosedDays reads the estimates.closed_days setting. Any bad item
// fails the whole value.
func ParseClosedDays(s string) ([]estapi.Date, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	if len(parts) > 200 {
		return nil, ErrClosedDays
	}
	out := make([]estapi.Date, 0, len(parts))
	for _, p := range parts {
		d, err := estapi.ParseDate(strings.TrimSpace(p))
		if err != nil {
			return nil, ErrClosedDays
		}
		out = append(out, d)
	}
	return out, nil
}
