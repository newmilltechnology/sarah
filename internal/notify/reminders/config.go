// Package reminders decides who gets an appointment reminder and when, from a
// clinic's settings and a list of appointments. It sends nothing and stores
// nothing: it returns a plan, which the notifications gateway sends.
//
// The clinic's settings are declared to the core's settings service
// (Settings) and read back with Load; the core stores them per clinic, locks
// them per clinic at ship time and audits every change.
//
// Privacy: a plan holds ids, channels and times only, never a name, an
// address or clinical text. This package imports nothing from the repository
// except internal/phiguard and internal/settings, and opens no network
// connection, file or database.
package reminders

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"newmill-platform/internal/phiguard"
)

// Channel is a reminder channel.
type Channel string

const (
	// ChannelEmail is an email reminder.
	ChannelEmail Channel = "email"
	// ChannelSMS is an SMS reminder.
	ChannelSMS Channel = "sms"
)

// Config is one clinic's reminder settings in usable form.
//
// QuietStart and QuietEnd are minutes after local midnight (0 to 1439). Quiet
// hours run from QuietStart up to QuietEnd, may wrap past midnight, and are
// off when the two are equal. No reminder is sent inside them.
type Config struct {
	Enabled    bool
	Channels   []Channel
	Offsets    []time.Duration
	QuietStart int
	QuietEnd   int
	SenderName string
}

// ErrInvalidSettings is returned for settings that cannot be used. Its text is
// the invalid code only and never repeats a value.
var ErrInvalidSettings error = &phiguard.ClientError{Code: phiguard.ErrInvalid}

const (
	minOffset     = 15 * time.Minute
	maxOffset     = 14 * 24 * time.Hour
	maxOffsets    = 3
	maxSenderName = 40
	minutesPerDay = 24 * 60
)

// Defaults returns the settings a clinic starts with: reminders off until the
// clinic turns them on, by email, 24 hours before, quiet from 21:00 to 08:00.
func Defaults() Config {
	return Config{
		Enabled:    false,
		Channels:   []Channel{ChannelEmail},
		Offsets:    []time.Duration{24 * time.Hour},
		QuietStart: 21 * 60,
		QuietEnd:   8 * 60,
	}
}

// Validate reports whether c can be used: at least one channel, each email
// or sms, no repeats; one to three offsets, each from 15 minutes to 14 days,
// no repeats; quiet hours in range; a sender name of at most 40 characters
// with no control character, "{{" or "}}", and not empty when reminders are
// on.
func (c Config) Validate() error {
	if len(c.Channels) == 0 {
		return ErrInvalidSettings
	}
	seenCh := map[Channel]bool{}
	for _, ch := range c.Channels {
		if (ch != ChannelEmail && ch != ChannelSMS) || seenCh[ch] {
			return ErrInvalidSettings
		}
		seenCh[ch] = true
	}
	if len(c.Offsets) == 0 || len(c.Offsets) > maxOffsets {
		return ErrInvalidSettings
	}
	seenOff := map[time.Duration]bool{}
	for _, o := range c.Offsets {
		if o < minOffset || o > maxOffset || seenOff[o] {
			return ErrInvalidSettings
		}
		seenOff[o] = true
	}
	if c.QuietStart < 0 || c.QuietStart >= minutesPerDay || c.QuietEnd < 0 || c.QuietEnd >= minutesPerDay {
		return ErrInvalidSettings
	}
	if !utf8.ValidString(c.SenderName) || utf8.RuneCountInString(c.SenderName) > maxSenderName ||
		strings.Contains(c.SenderName, "{{") || strings.Contains(c.SenderName, "}}") {
		return ErrInvalidSettings
	}
	for _, r := range c.SenderName {
		if unicode.IsControl(r) {
			return ErrInvalidSettings
		}
	}
	if c.Enabled && strings.TrimSpace(c.SenderName) == "" {
		return ErrInvalidSettings
	}
	return nil
}
