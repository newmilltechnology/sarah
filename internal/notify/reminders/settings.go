package reminders

import (
	"context"
	"strconv"
	"time"

	"newmill-platform/internal/settings"
)

// Setting keys, declared to the core by Settings.
const (
	KeyEnabled     = "reminders.enabled"
	KeyChannels    = "reminders.channels"
	KeyFirstHours  = "reminders.first_hours"
	KeySecondHours = "reminders.second_hours"
	KeyQuietStart  = "reminders.quiet_start"
	KeyQuietEnd    = "reminders.quiet_end"
	KeySenderName  = "reminders.sender_name"
)

// Values of the reminders.channels choice.
const (
	choiceEmail       = "email"
	choiceSMS         = "sms"
	choiceEmailAndSMS = "email_and_sms"
)

// Settings returns this module's settings, for the core's Settings page. The
// core registers them in internal/serverwire.
func Settings() []settings.Def {
	return []settings.Def{
		{Key: KeyEnabled, Label: "Send appointment reminders", Kind: settings.Bool, Default: "false",
			Help: "Turn on to send clients a reminder before each booked appointment."},
		{Key: KeyChannels, Label: "Reminder channels", Kind: settings.Choice, Default: choiceEmail,
			Choices: []string{choiceEmail, choiceSMS, choiceEmailAndSMS},
			Help:    "How reminders are sent. A client still gets only the channels they agreed to."},
		{Key: KeyFirstHours, Label: "First reminder, hours before", Kind: settings.Int, Default: "24", Min: 1, Max: 336,
			Help: "How many hours before the appointment the first reminder goes out."},
		{Key: KeySecondHours, Label: "Second reminder, hours before", Kind: settings.Int, Default: "0", Min: 0, Max: 336,
			Help: "How many hours before the appointment a second reminder goes out. 0 means none."},
		{Key: KeyQuietStart, Label: "Quiet hours start (hour of day)", Kind: settings.Int, Default: "21", Min: 0, Max: 23,
			Help: "No reminder is sent from this hour. A reminder that would fall in quiet hours goes out just before they start."},
		{Key: KeyQuietEnd, Label: "Quiet hours end (hour of day)", Kind: settings.Int, Default: "8", Min: 0, Max: 23,
			Help: "Reminders may be sent again from this hour. The same start and end hour means no quiet hours."},
		{Key: KeySenderName, Label: "Name reminders are signed with", Kind: settings.Text, Default: "",
			Help: "Up to 40 characters. A neutral name keeps the kind of care private."},
	}
}

// Load reads one clinic's reminder settings and returns them as a Config,
// with Validate's result. A read error is returned as it came. Load writes
// nothing.
func Load(ctx context.Context, s *settings.Settings, tenantID string) (Config, error) {
	get := func(key string) (string, error) { return s.Get(ctx, tenantID, key) }
	var c Config
	enabled, err := get(KeyEnabled)
	if err != nil {
		return Config{}, err
	}
	c.Enabled = enabled == "true"

	channels, err := get(KeyChannels)
	if err != nil {
		return Config{}, err
	}
	switch channels {
	case choiceEmail:
		c.Channels = []Channel{ChannelEmail}
	case choiceSMS:
		c.Channels = []Channel{ChannelSMS}
	case choiceEmailAndSMS:
		c.Channels = []Channel{ChannelEmail, ChannelSMS}
	default:
		return Config{}, ErrInvalidSettings
	}

	ints := map[string]int{}
	for _, key := range []string{KeyFirstHours, KeySecondHours, KeyQuietStart, KeyQuietEnd} {
		v, err := get(key)
		if err != nil {
			return Config{}, err
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return Config{}, ErrInvalidSettings
		}
		ints[key] = n
	}
	first, second := ints[KeyFirstHours], ints[KeySecondHours]
	if second == first {
		return Config{}, ErrInvalidSettings
	}
	c.Offsets = []time.Duration{time.Duration(first) * time.Hour}
	if second != 0 {
		c.Offsets = append(c.Offsets, time.Duration(second)*time.Hour)
	}
	c.QuietStart = ints[KeyQuietStart] * 60
	c.QuietEnd = ints[KeyQuietEnd] * 60

	name, err := get(KeySenderName)
	if err != nil {
		return Config{}, err
	}
	c.SenderName = name
	return c, c.Validate()
}
