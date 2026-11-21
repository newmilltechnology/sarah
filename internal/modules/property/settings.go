package property

import (
	"context"
	"strconv"
	"time"

	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/settings"
)

// The keys of the property settings. The core stores, locks and audits the
// values; this module only declares and reads them.
const (
	KeyEnabled            = "property.enabled"
	KeyRentDueDay         = "property.rent_due_day"
	KeyGraceDays          = "property.grace_days"
	KeyLateFee            = "property.late_fee_cents"
	KeyReminderDaysBefore = "property.reminder_days_before"
	KeyReminderChannel    = "property.reminder_channel"
	KeyLateNotice         = "property.late_notice"
	KeyTakeCards          = "property.take_card_payments"
	KeySenderName         = "property.sender_name"
	KeyKeepDays           = "property.keep_days_after_lease"
	KeyAfterHoursPhone    = "property.after_hours_phone"
	KeyTimeZone           = "property.time_zone"
)

// The choices of the reminder channel.
const (
	ChannelOff   = "off"
	ChannelEmail = "email"
	ChannelSMS   = "sms"
)

// DefaultKeepDays and MaxKeepDays bound the keep-for-N-days setting.
const (
	DefaultKeepDays = 30
	MaxKeepDays     = 3650
)

// MaxLateFeeCents is the largest late fee: USD 10,000.00.
const MaxLateFeeCents = 1000000

// Config is one business's property settings, read from the core.
type Config struct {
	Enabled            bool
	RentDueDay         int // the default due day of a new lease
	GraceDays          int
	LateFee            payments.Money
	ReminderDaysBefore int
	ReminderChannel    string // off, email or sms
	LateNotice         bool
	TakeCards          bool
	SenderName         string // signs reminders; reminders wait until it is set
	KeepDays           int    // days after the last lease ends before a former resident's data is erased
	AfterHoursPhone    string // shown to residents for emergencies; empty shows none
	TimeZone           string // IANA name, such as Pacific/Honolulu; empty is the server's own zone
}

// DefaultConfig is the settings of a business that has set nothing: the
// module off, rent due on the 1st, 5 grace days, no late fee, no reminders,
// no card payments.
func DefaultConfig() Config {
	return Config{RentDueDay: 1, GraceDays: 5, LateFee: payments.Dollars(0), ReminderDaysBefore: 3, ReminderChannel: ChannelOff, KeepDays: DefaultKeepDays}
}

// Settings declares the property settings for the core's Settings page, in
// a fixed order. Serverwire registers it with the core.
func Settings() []settings.Def {
	return []settings.Def{
		{Key: KeyEnabled, Label: "Property management", Kind: settings.Bool, Default: "false",
			Help: "Turns the property management module on: properties, units, residents, leases, rent and maintenance."},
		{Key: KeyRentDueDay, Label: "Rent due day", Kind: settings.Int, Default: "1", Min: 1, Max: 28,
			Help: "The day of the month rent is due on a new lease. Each lease keeps its own due day."},
		{Key: KeyGraceDays, Label: "Grace days", Kind: settings.Int, Default: "5", Min: 0, Max: 30,
			Help: "Days after the due day before rent counts as late."},
		{Key: KeyLateFee, Label: "Late fee (cents)", Kind: settings.Int, Default: "0", Min: 0, Max: MaxLateFeeCents,
			Help: "Added once a month to a lease that still owes after the grace days. 0 means no late fee."},
		{Key: KeyReminderDaysBefore, Label: "Rent reminder, days before", Kind: settings.Int, Default: "3", Min: 0, Max: 14,
			Help: "How many days before the due day the rent reminder goes out."},
		{Key: KeyReminderChannel, Label: "Rent reminders by", Kind: settings.Choice, Default: ChannelOff,
			Choices: []string{ChannelOff, ChannelEmail, ChannelSMS},
			Help:    "Sends rent reminders to residents who agreed to that channel. Off sends none."},
		{Key: KeyLateNotice, Label: "Send a late notice", Kind: settings.Bool, Default: "false",
			Help: "Sends residents a notice, on the reminder channel, the day after the grace days end while rent is owed."},
		{Key: KeyTakeCards, Label: "Take card payments", Kind: settings.Bool, Default: "false",
			Help: "Lets the office take card payments through the payment processor. Cash and check are always allowed."},
		{Key: KeySenderName, Label: "Reminders signed as", Kind: settings.Text, Default: "",
			Help: "The business name rent reminders are signed with, up to 64 characters. No reminder goes out while it is empty."},
		{Key: KeyKeepDays, Label: "Keep former residents' data, days", Kind: settings.Int, Default: "30", Min: 0, Max: MaxKeepDays,
			Help: "Days after a resident's last lease ends before their name, contact details, documents and photos are erased. Nothing is erased while they owe money (Arrears) until it is paid or written off."},
		{Key: KeyAfterHoursPhone, Label: "After-hours emergency number", Kind: settings.Text, Default: "",
			Help: "Shown to residents on their repair pages and after they report an emergency. Leave empty to show none."},
		{Key: KeyTimeZone, Label: "Time zone", Kind: settings.Text, Default: "",
			Help: "The time zone visit times are told to residents in, as a name such as Pacific/Honolulu. Leave empty to use this computer's own time zone. No entry notice goes out while the name is not one the computer knows."},
	}
}

// LoadConfig reads one business's property settings through the core.
func LoadConfig(ctx context.Context, s *settings.Settings, tenantID string) (Config, error) {
	out := DefaultConfig()
	var err error
	if out.Enabled, err = s.Bool(ctx, tenantID, KeyEnabled); err != nil {
		return Config{}, err
	}
	if out.LateNotice, err = s.Bool(ctx, tenantID, KeyLateNotice); err != nil {
		return Config{}, err
	}
	if out.TakeCards, err = s.Bool(ctx, tenantID, KeyTakeCards); err != nil {
		return Config{}, err
	}
	if out.ReminderChannel, err = s.Get(ctx, tenantID, KeyReminderChannel); err != nil {
		return Config{}, err
	}
	if out.SenderName, err = s.Get(ctx, tenantID, KeySenderName); err != nil {
		return Config{}, err
	}
	if out.TimeZone, err = s.Get(ctx, tenantID, KeyTimeZone); err != nil {
		return Config{}, err
	}
	if out.AfterHoursPhone, err = s.Get(ctx, tenantID, KeyAfterHoursPhone); err != nil {
		return Config{}, err
	}
	var fee int
	for _, f := range []struct {
		key string
		dst *int
	}{{KeyRentDueDay, &out.RentDueDay}, {KeyGraceDays, &out.GraceDays}, {KeyLateFee, &fee}, {KeyReminderDaysBefore, &out.ReminderDaysBefore}, {KeyKeepDays, &out.KeepDays}} {
		v, err := s.Get(ctx, tenantID, f.key)
		if err != nil {
			return Config{}, err
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return Config{}, settings.ErrInvalid
		}
		*f.dst = n
	}
	out.LateFee = payments.Dollars(int64(fee))
	return out, nil
}

// Zone is where visit times are told: the named zone, or the server's own
// when none is set. A name the computer does not know is an error.
func (c Config) Zone() (*time.Location, error) {
	if c.TimeZone == "" {
		return time.Local, nil
	}
	return time.LoadLocation(c.TimeZone)
}
