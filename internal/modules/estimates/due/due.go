// Package due works out which booked appointments still need a Good Faith
// Estimate, and by when (45 CFR 149.610(b)(1)(vi)).
//
// It holds no state and listens to nothing: scheduling publishes no module
// events yet (its events outbox is still to be built), so the caller hands
// in the bookings, today, the clients' self-pay flags and their issued
// estimates, and gets the list back. When scheduling's events arrive, a
// listener calls the same List for the one booking it was told about. It
// never issues an estimate: a person reviews and issues (S: the charges and
// any diagnosis are the clinician's call).
package due

import (
	"context"
	"sort"

	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/estapi"
	"newmill-platform/internal/settings"
)

// Booking is one booked appointment: ids and dates only.
type Booking struct {
	AppointmentID string
	ClientRef     string
	TypeID        string
	BookedOn      estapi.Date // the day it was scheduled, in the clinic's time zone
	ServiceOn     estapi.Date // the day of the appointment, in the clinic's time zone
}

// Item is a booking that needs an estimate, and by when.
type Item struct {
	Booking
	Due     estimates.Due
	Overdue bool // today is after Due.By
}

// Covers reports whether an issued estimate covers a service on day: its
// scheduled date or a line's date of service is day, or its recurring scope
// runs over day. A superseded or draft estimate covers nothing.
func Covers(g estimates.GFE, day estapi.Date) bool {
	if g.Status != estimates.Issued {
		return false
	}
	if g.ScheduledOn != nil && *g.ScheduledOn == day {
		return true
	}
	for _, l := range g.Lines {
		if l.Line.DateOfService == day {
			return true
		}
	}
	if r := g.Recurring; r != nil && !day.Before(r.From) && !day.After(r.To) {
		return true
	}
	return false
}

// List returns the bookings that need an estimate: the client is self-pay,
// the rule sets a deadline (booked at least 3 business days ahead), the
// appointment is not past, and no issued estimate of the client covers the
// day. Ordered by deadline, then service day, then appointment id.
// selfPay reports a client's flag; issued holds each client's estimates.
func List(cal estimates.Calendar, today estapi.Date, bookings []Booking, selfPay func(clientRef string) bool,
	issued map[string][]estimates.GFE) []Item {
	var out []Item
	for _, b := range bookings {
		if b.ServiceOn.Before(today) || !selfPay(b.ClientRef) {
			continue
		}
		d := estimates.DueOnScheduling(cal, b.BookedOn, b.ServiceOn)
		if !d.Required {
			continue
		}
		covered := false
		for _, g := range issued[b.ClientRef] {
			if Covers(g, b.ServiceOn) {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		out = append(out, Item{Booking: b, Due: d, Overdue: today.After(d.By)})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Due.By != b.Due.By {
			return a.Due.By.Before(b.Due.By)
		}
		if a.ServiceOn != b.ServiceOn {
			return a.ServiceOn.Before(b.ServiceOn)
		}
		return a.AppointmentID < b.AppointmentID
	})
	return out
}

// ClinicCalendar builds the business-day calendar from the clinic's
// settings: US federal holidays when estimates.federal_holidays is on, plus
// its own closed days, for the given years.
func ClinicCalendar(ctx context.Context, s *settings.Settings, tenantID string, years ...int) (estimates.Calendar, error) {
	federal, err := s.Bool(ctx, tenantID, estimates.SettingFederalHolidays)
	if err != nil {
		return estimates.Calendar{}, err
	}
	raw, err := s.Get(ctx, tenantID, estimates.SettingClosedDays)
	if err != nil {
		return estimates.Calendar{}, err
	}
	closed, err := estimates.ParseClosedDays(raw)
	if err != nil {
		return estimates.Calendar{}, err
	}
	return estimates.CalendarFor(federal, closed, years...), nil
}

// FlagOnBooking reports whether the clinic wants the list at all
// (estimates.flag_due_on_booking).
func FlagOnBooking(ctx context.Context, s *settings.Settings, tenantID string) (bool, error) {
	return s.Bool(ctx, tenantID, estimates.SettingFlagDueOnBooking)
}
