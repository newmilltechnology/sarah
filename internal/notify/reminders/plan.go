package reminders

import (
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Appointment is what the planner needs to know about one appointment.
//
// Status is the scheduling status text. TimeZone is the IANA name of the
// clinician's schedule. ClientChannels are the channels the client agreed to;
// empty means the client takes no reminders.
type Appointment struct {
	ID             string
	ClientRef      string
	ClinicianID    string
	Start          time.Time
	Status         string
	TimeZone       string
	ClientChannels []Channel
}

// Reminder is one reminder to send: ids, a channel and times only.
//
// Key identifies the reminder for sending it once: the same appointment,
// start, channel and offset always give the same key, and a rescheduled
// appointment gets new keys.
type Reminder struct {
	AppointmentID string
	ClientRef     string
	Channel       Channel
	Offset        time.Duration
	SendAt        time.Time
	Key           string
}

// LogValue logs the appointment id, channel, send time and key only.
func (r Reminder) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("appointment_id", r.AppointmentID),
		slog.String("channel", string(r.Channel)),
		slog.Time("send_at", r.SendAt),
		slog.String("key", r.Key),
	)
}

// Skipped counts the appointments a plan left out, by reason, so a caller can
// show counts without naming anyone.
type Skipped struct {
	BadTimeZone int
	NoChannel   int
	NotUpcoming int
}

// staleAfter is how late a reminder may be and still be sent.
const staleAfter = 15 * time.Minute

// Plan returns the reminders for appts under c, as of now. See PlanReport.
func Plan(c Config, appts []Appointment, now time.Time) ([]Reminder, error) {
	plan, _, err := PlanReport(c, appts, now)
	return plan, err
}

// PlanReport returns the reminders for appts under c, as of now, and the
// counts of appointments left out.
//
// Only booked or confirmed appointments that start after now get reminders,
// on the channels both the clinic and the client allow, in the clinic's
// channel order. Each offset gives one reminder per channel, at Start minus
// the offset; one that falls inside quiet hours, in the appointment's time
// zone, moves earlier to the moment that quiet period began. A reminder more
// than 15 minutes late is dropped, so a server that was down does not send a
// burst of stale reminders. An appointment whose time zone cannot be loaded is
// skipped, not fatal. The result is sorted by SendAt, then appointment id,
// channel and offset; it is empty, never nil, when reminders are off.
func PlanReport(c Config, appts []Appointment, now time.Time) ([]Reminder, Skipped, error) {
	var skipped Skipped
	if err := c.Validate(); err != nil {
		return nil, skipped, err
	}
	plan := []Reminder{}
	if !c.Enabled {
		return plan, skipped, nil
	}
	for _, a := range appts {
		if (a.Status != "booked" && a.Status != "confirmed") || !a.Start.After(now) {
			skipped.NotUpcoming++
			continue
		}
		channels := shared(c.Channels, a.ClientChannels)
		if len(channels) == 0 {
			skipped.NoChannel++
			continue
		}
		loc, err := time.LoadLocation(a.TimeZone)
		if err != nil || a.TimeZone == "" {
			skipped.BadTimeZone++
			continue
		}
		for _, off := range c.Offsets {
			sendAt := quietAdjust(a.Start.Add(-off), loc, c.QuietStart, c.QuietEnd)
			if !sendAt.After(now.Add(-staleAfter)) {
				continue
			}
			for _, ch := range channels {
				plan = append(plan, Reminder{
					AppointmentID: a.ID,
					ClientRef:     a.ClientRef,
					Channel:       ch,
					Offset:        off,
					SendAt:        sendAt,
					Key:           key(a.ID, a.Start, ch, off),
				})
			}
		}
	}
	sort.SliceStable(plan, func(i, j int) bool {
		a, b := plan[i], plan[j]
		if !a.SendAt.Equal(b.SendAt) {
			return a.SendAt.Before(b.SendAt)
		}
		if a.AppointmentID != b.AppointmentID {
			return a.AppointmentID < b.AppointmentID
		}
		if a.Channel != b.Channel {
			return a.Channel < b.Channel
		}
		return a.Offset < b.Offset
	})
	return plan, skipped, nil
}

// Due returns the reminders of plan whose SendAt is at or before now, in plan
// order.
func Due(plan []Reminder, now time.Time) []Reminder {
	out := []Reminder{}
	for _, r := range plan {
		if !r.SendAt.After(now) {
			out = append(out, r)
		}
	}
	return out
}

// shared returns the channels in both clinic and client, in clinic order.
func shared(clinic, client []Channel) []Channel {
	var out []Channel
	for _, ch := range clinic {
		for _, cc := range client {
			if ch == cc {
				out = append(out, ch)
				break
			}
		}
	}
	return out
}

// quietAdjust moves t earlier to the start of the quiet period it falls in,
// judged on the local wall clock in loc. Equal start and end mean no quiet
// hours.
func quietAdjust(t time.Time, loc *time.Location, start, end int) time.Time {
	if start == end {
		return t
	}
	lt := t.In(loc)
	m := lt.Hour()*60 + lt.Minute()
	y, mo, d := lt.Date()
	if start < end {
		if m >= start && m < end {
			return time.Date(y, mo, d, start/60, start%60, 0, 0, loc)
		}
		return t
	}
	switch {
	case m >= start:
		return time.Date(y, mo, d, start/60, start%60, 0, 0, loc)
	case m < end:
		return time.Date(y, mo, d-1, start/60, start%60, 0, 0, loc)
	default:
		return t
	}
}

// key is the hex of the first 16 bytes of SHA-256 over the appointment id,
// the start in UTC RFC 3339, the channel and the offset in nanoseconds,
// joined with "|".
func key(apptID string, start time.Time, ch Channel, off time.Duration) string {
	s := strings.Join([]string{apptID, start.UTC().Format(time.RFC3339), string(ch), strconv.FormatInt(int64(off), 10)}, "|")
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:16])
}
