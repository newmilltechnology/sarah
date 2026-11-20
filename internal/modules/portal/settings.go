package portal

import (
	"context"
	"strconv"
	"time"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/settings"
)

// Setting keys this module declares with the core's settings mechanism.
const (
	SettingEnabled             = "portal.enabled"
	SettingSelfBooking         = "portal.self_booking"
	SettingBookingConfirmation = "portal.booking_needs_confirmation"
	SettingBirthDateCheck      = "portal.birthdate_check"
	SettingLinkLifetimeDays    = "portal.link_lifetime_days"
	SettingLockAfterTries      = "portal.lock_after_tries"
)

// Settings returns the portal's per-clinic settings. The core's Settings
// page and ship-time locks cover them; this module declares them only.
func Settings() []settings.Def {
	return []settings.Def{
		{
			Key: SettingEnabled, Kind: settings.Bool, Default: "false",
			Label: "Client portal",
			Help:  "Lets clients use links the clinic sends them to fill in intake forms from home. Off until the clinic is ready to send links.",
		},
		{
			Key: SettingSelfBooking, Kind: settings.Bool, Default: "false",
			Label: "Clients can ask for appointments",
			Help:  "Shows open slots on the portal so a client can ask for one. A request never books by itself.",
		},
		{
			Key: SettingBookingConfirmation, Kind: settings.Bool, Default: "true",
			Label: "Staff confirm every request",
			Help:  "A client's appointment request waits in the staff queue until someone confirms or declines it.",
		},
		{
			Key: SettingBirthDateCheck, Kind: settings.Bool, Default: "true",
			Label: "Ask for date of birth before a form opens",
			Help:  "The client must enter the date of birth on file before an intake link opens. Wrong tries count toward locking the link.",
		},
		{
			Key: SettingLinkLifetimeDays, Kind: settings.Int, Min: 1, Max: 30, Default: "7",
			Label: "Days a link stays open",
			Help:  "How many days a new intake link works before it expires, from 1 to 30.",
		},
		{
			Key: SettingLockAfterTries, Kind: settings.Int, Min: 3, Max: 10, Default: "5",
			Label: "Wrong dates of birth before a link locks",
			Help:  "After this many wrong dates of birth the link closes for good and staff must send a new one, from 3 to 10.",
		},
	}
}

// settingInt reads an Int setting for the clinic.
func settingInt(ctx context.Context, s *settings.Settings, tenantID, key string) (int, error) {
	v, err := s.Get(ctx, tenantID, key)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(v)
}

// linkLifetime is the clinic's link lifetime, portal.link_lifetime_days.
func (s *Service) linkLifetime(ctx context.Context, tenantID string) (time.Duration, error) {
	days, err := settingInt(ctx, s.settings, tenantID, SettingLinkLifetimeDays)
	if err != nil {
		return 0, err
	}
	return time.Duration(days) * 24 * time.Hour, nil
}

// lockAfter is the clinic's number of wrong tries that lock a link,
// portal.lock_after_tries.
func (s *Service) lockAfter(ctx context.Context, tenantID string) (int, error) {
	return settingInt(ctx, s.settings, tenantID, SettingLockAfterTries)
}

// Enabled reports whether the clinic has the portal on, portal.enabled. A
// clinic id that is not a uuid, or a setting that cannot be read, is off.
func (s *Service) Enabled(ctx context.Context, tenantID string) bool {
	if !ids.IsUUID(tenantID) {
		return false
	}
	on, err := s.settings.Bool(ctx, tenantID, SettingEnabled)
	return err == nil && on
}

// SelfBookingEnabled reports whether the clinic has both the portal and
// self-booking on, portal.enabled and portal.self_booking. A setting that
// cannot be read is off.
func (s *Service) SelfBookingEnabled(ctx context.Context, tenantID string) bool {
	if !s.Enabled(ctx, tenantID) {
		return false
	}
	on, err := s.settings.Bool(ctx, tenantID, SettingSelfBooking)
	return err == nil && on
}

// BirthDateCheckOn reports whether the clinic asks for the date of birth
// before a form opens, portal.birthdate_check. A setting that cannot be read
// is on.
func (s *Service) BirthDateCheckOn(ctx context.Context, tenantID string) bool {
	on, err := s.settings.Bool(ctx, tenantID, SettingBirthDateCheck)
	return err != nil || on
}
