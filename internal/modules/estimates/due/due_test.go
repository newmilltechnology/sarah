package due

import (
	"context"
	"testing"
	"time"

	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/estapi"
	"newmill-platform/internal/settings"
)

func day(m time.Month, d int) estapi.Date { return estapi.Date{Year: 2026, Month: m, Day: d} }

const (
	selfPayClient = "5f100000-0000-4000-8000-0000000000c1"
	insuredClient = "5f100000-0000-4000-8000-0000000000c2"
)

func TestList(t *testing.T) {
	cal := estimates.DefaultCalendar(2026, 2027)
	today := day(time.November, 9)
	bookings := []Booking{
		// Booked 11-02 for 11-30 (at least 10 business days): due 11-05, overdue on 11-09.
		{AppointmentID: "a1", ClientRef: selfPayClient, BookedOn: day(time.November, 2), ServiceOn: day(time.November, 30)},
		// Booked 11-09 for 11-16 (3 to 9 business days): due 11-10.
		{AppointmentID: "a2", ClientRef: selfPayClient, BookedOn: day(time.November, 9), ServiceOn: day(time.November, 16)},
		// Under 3 business days ahead: no deadline.
		{AppointmentID: "a3", ClientRef: selfPayClient, BookedOn: day(time.November, 9), ServiceOn: day(time.November, 11)},
		// Not self-pay.
		{AppointmentID: "a4", ClientRef: insuredClient, BookedOn: day(time.November, 2), ServiceOn: day(time.November, 30)},
		// Covered by an issued estimate's recurring scope.
		{AppointmentID: "a5", ClientRef: selfPayClient, BookedOn: day(time.November, 2), ServiceOn: day(time.December, 14)},
		// In the past.
		{AppointmentID: "a6", ClientRef: selfPayClient, BookedOn: day(time.October, 1), ServiceOn: day(time.November, 6)},
	}
	issued := map[string][]estimates.GFE{selfPayClient: {
		{Status: estimates.Issued, Recurring: &estimates.RecurringScope{Every: "week", Count: 4, From: day(time.December, 7), To: day(time.December, 28)}},
		{Status: estimates.Superseded, Recurring: &estimates.RecurringScope{Every: "week", Count: 4, From: day(time.November, 1), To: day(time.November, 30)}},
	}}
	got := List(cal, today, bookings, func(c string) bool { return c == selfPayClient }, issued)
	if len(got) != 2 {
		t.Fatalf("got %d items, want 2: %+v", len(got), got)
	}
	if got[0].AppointmentID != "a1" || got[0].Due.By != day(time.November, 5) || !got[0].Overdue ||
		got[0].Due.Rule != estimates.RuleScheduled10 {
		t.Fatalf("first item %+v", got[0])
	}
	if got[1].AppointmentID != "a2" || got[1].Due.By != day(time.November, 10) || got[1].Overdue {
		t.Fatalf("second item %+v", got[1])
	}
}

func TestCovers(t *testing.T) {
	d := day(time.December, 1)
	g := estimates.GFE{Status: estimates.Issued, ScheduledOn: &d}
	if !Covers(g, d) || Covers(g, day(time.December, 2)) {
		t.Fatal("scheduled date")
	}
	g = estimates.GFE{Status: estimates.Issued, Lines: []estimates.GFELine{{Line: estapi.ServiceLine{DateOfService: d}}}}
	if !Covers(g, d) {
		t.Fatal("line date")
	}
	g.Status = estimates.Superseded
	if Covers(g, d) {
		t.Fatal("a superseded estimate covers nothing")
	}
}

func TestClinicCalendar(t *testing.T) {
	ctx := context.Background()
	reg := settings.NewRegistry()
	if err := reg.Register(estimates.Settings()...); err != nil {
		t.Fatal(err)
	}
	s := &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
	tenant := "5f100000-0000-4000-8000-00000000000a"
	cal, err := ClinicCalendar(ctx, s, tenant, 2026)
	if err != nil {
		t.Fatal(err)
	}
	if cal.IsBusinessDay(day(time.November, 26)) {
		t.Fatal("Thanksgiving counted as a business day by default")
	}
	if err := s.Set(ctx, tenant, estimates.SettingFederalHolidays, "false", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(ctx, tenant, estimates.SettingClosedDays, "2026-11-27", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	cal, err = ClinicCalendar(ctx, s, tenant, 2026)
	if err != nil {
		t.Fatal(err)
	}
	if !cal.IsBusinessDay(day(time.November, 26)) || cal.IsBusinessDay(day(time.November, 27)) {
		t.Fatal("clinic settings not applied")
	}
	on, err := FlagOnBooking(ctx, s, tenant)
	if err != nil || !on {
		t.Fatalf("flag on booking default: %v %v", on, err)
	}
}
