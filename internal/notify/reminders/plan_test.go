package reminders

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

const (
	apptA   = "00000000-0000-4000-8000-0000000000a1"
	apptB   = "00000000-0000-4000-8000-0000000000b2"
	client1 = "00000000-0000-4000-8000-0000000000c1"
	clin1   = "00000000-0000-4000-8000-0000000000d1"
)

func on() Config {
	c := Defaults()
	c.Enabled = true
	c.SenderName = "SYNTH Clinic"
	c.QuietStart, c.QuietEnd = 0, 0
	return c
}

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Skipf("time zone data for %s not available: %v", name, err)
	}
	return loc
}

func appt(id string, start time.Time, status string, chans ...Channel) Appointment {
	return Appointment{ID: id, ClientRef: client1, ClinicianID: clin1, Start: start, Status: status, TimeZone: "UTC", ClientChannels: chans}
}

func TestPlanOffsetsAndChannels(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	start := now.Add(72 * time.Hour)
	c := on()
	c.Channels = []Channel{ChannelSMS, ChannelEmail}
	c.Offsets = []time.Duration{24 * time.Hour, 2 * time.Hour}
	plan, err := Plan(c, []Appointment{appt(apptA, start, "booked", ChannelEmail, ChannelSMS)}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 4 {
		t.Fatalf("got %d reminders, want 4", len(plan))
	}
	wantAt := []time.Time{start.Add(-24 * time.Hour), start.Add(-24 * time.Hour), start.Add(-2 * time.Hour), start.Add(-2 * time.Hour)}
	for i, r := range plan {
		if !r.SendAt.Equal(wantAt[i]) {
			t.Errorf("reminder %d at %v, want %v", i, r.SendAt, wantAt[i])
		}
		if r.AppointmentID != apptA || r.ClientRef != client1 {
			t.Errorf("reminder %d has the wrong ids", i)
		}
	}
	if plan[0].Channel != ChannelEmail || plan[1].Channel != ChannelSMS {
		t.Errorf("same time and appointment sort by channel")
	}
}

func TestPlanSkips(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	future := now.Add(48 * time.Hour)
	var appts []Appointment
	for i, st := range []string{"cancelled", "late_cancelled", "no_show", "attended", "unknown"} {
		appts = append(appts, appt("00000000-0000-4000-8000-00000000000"+string(rune('1'+i)), future, st, ChannelEmail))
	}
	appts = append(appts, appt(apptA, now.Add(-time.Hour), "booked", ChannelEmail))
	appts = append(appts, appt(apptB, now, "confirmed", ChannelEmail))
	noCh := appt("00000000-0000-4000-8000-0000000000e1", future, "booked", ChannelSMS)
	none := appt("00000000-0000-4000-8000-0000000000e2", future, "booked")
	badTZ := appt("00000000-0000-4000-8000-0000000000e3", future, "booked", ChannelEmail)
	badTZ.TimeZone = "Mars/Olympus_Mons"
	emptyTZ := appt("00000000-0000-4000-8000-0000000000e4", future, "booked", ChannelEmail)
	emptyTZ.TimeZone = ""
	appts = append(appts, noCh, none, badTZ, emptyTZ)
	plan, skipped, err := PlanReport(on(), appts, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 0 {
		t.Fatalf("got %d reminders, want none", len(plan))
	}
	if skipped != (Skipped{BadTimeZone: 2, NoChannel: 2, NotUpcoming: 7}) {
		t.Fatalf("skipped = %+v", skipped)
	}
}

func TestPlanOffAndInvalid(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	a := []Appointment{appt(apptA, now.Add(48*time.Hour), "booked", ChannelEmail)}
	plan, err := Plan(Defaults(), a, now)
	if err != nil || plan == nil || len(plan) != 0 {
		t.Fatalf("off: plan %v err %v; want empty non-nil", plan, err)
	}
	bad := on()
	bad.Offsets = nil
	if _, err := Plan(bad, a, now); !errors.Is(err, ErrInvalidSettings) {
		t.Fatalf("invalid config: err = %v", err)
	}
}

func TestPlanQuietHours(t *testing.T) {
	chicago := mustLoc(t, "America/Chicago")
	start := time.Date(2026, 11, 24, 9, 0, 0, 0, chicago)
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	c := on()
	c.Offsets = []time.Duration{2 * time.Hour}
	c.QuietStart, c.QuietEnd = 21*60, 8*60
	a := appt(apptA, start, "booked", ChannelEmail)
	a.TimeZone = "America/Chicago"
	plan, err := Plan(c, []Appointment{a}, now)
	if err != nil || len(plan) != 1 {
		t.Fatalf("plan %v err %v", plan, err)
	}
	want := time.Date(2026, 11, 23, 21, 0, 0, 0, chicago)
	if !plan[0].SendAt.Equal(want) {
		t.Fatalf("SendAt %v, want %v", plan[0].SendAt.In(chicago), want)
	}
	// 23:30 is inside a wrapping window too: back to 21:00 the same evening.
	a.Start = time.Date(2026, 11, 25, 1, 30, 0, 0, chicago)
	plan, _ = Plan(c, []Appointment{a}, now)
	if want := time.Date(2026, 11, 24, 21, 0, 0, 0, chicago); !plan[0].SendAt.Equal(want) {
		t.Fatalf("23:30 moved to %v, want %v", plan[0].SendAt.In(chicago), want)
	}
	// A window that does not wrap: quiet 12:00 to 13:00.
	c.QuietStart, c.QuietEnd = 12*60, 13*60
	a.Start = time.Date(2026, 11, 24, 14, 30, 0, 0, chicago)
	plan, _ = Plan(c, []Appointment{a}, now)
	if want := time.Date(2026, 11, 24, 12, 0, 0, 0, chicago); !plan[0].SendAt.Equal(want) {
		t.Fatalf("12:30 moved to %v, want %v", plan[0].SendAt.In(chicago), want)
	}
	// Exactly at quiet end is not quiet.
	a.Start = time.Date(2026, 11, 24, 15, 0, 0, 0, chicago)
	plan, _ = Plan(c, []Appointment{a}, now)
	if want := time.Date(2026, 11, 24, 13, 0, 0, 0, chicago); !plan[0].SendAt.Equal(want) {
		t.Fatalf("13:00 moved to %v, want it unchanged", plan[0].SendAt.In(chicago))
	}
}

func TestPlanQuietHoursAcrossDST(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	// DST ends 2026-11-01 at 02:00 local. An appointment at 10:00 on the
	// Sunday with a 12h offset is 23:00 Saturday local wall time (EDT), which
	// is inside 21:00 to 08:00 and moves to 21:00 Saturday EDT.
	start := time.Date(2026, 11, 1, 10, 0, 0, 0, ny)
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	c := on()
	c.Offsets = []time.Duration{12 * time.Hour}
	c.QuietStart, c.QuietEnd = 21*60, 8*60
	a := appt(apptA, start, "booked", ChannelEmail)
	a.TimeZone = "America/New_York"
	plan, err := Plan(c, []Appointment{a}, now)
	if err != nil || len(plan) != 1 {
		t.Fatalf("plan %v err %v", plan, err)
	}
	want := time.Date(2026, 10, 31, 21, 0, 0, 0, ny)
	if !plan[0].SendAt.Equal(want) {
		t.Fatalf("SendAt %v, want %v", plan[0].SendAt.In(ny), want)
	}
	if plan[0].SendAt.In(ny).Hour() != 21 {
		t.Fatal("quiet start must be 21:00 on the local wall clock")
	}
	// Spring forward 2027-03-14: 15:00 Sunday minus 12h is 02:00 local,
	// which does not exist; the instant is 03:00 EDT, inside quiet hours,
	// and moves to 21:00 Saturday EST.
	start = time.Date(2027, 3, 14, 15, 0, 0, 0, ny)
	a.Start = start
	plan, _ = Plan(c, []Appointment{a}, time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC))
	if want := time.Date(2027, 3, 13, 21, 0, 0, 0, ny); !plan[0].SendAt.Equal(want) {
		t.Fatalf("spring forward: SendAt %v, want %v", plan[0].SendAt.In(ny), want)
	}
}

func TestPlanDropsStale(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	c := on()
	c.Offsets = []time.Duration{24 * time.Hour, 2 * time.Hour}
	// Starts in 23h: the 24h reminder was due an hour ago and is dropped;
	// the 2h one stays.
	plan, _ := Plan(c, []Appointment{appt(apptA, now.Add(23*time.Hour), "booked", ChannelEmail)}, now)
	if len(plan) != 1 || plan[0].Offset != 2*time.Hour {
		t.Fatalf("plan = %+v", plan)
	}
	// Due 15 minutes ago exactly is dropped; 14 minutes ago is kept.
	plan, _ = Plan(c, []Appointment{appt(apptA, now.Add(24*time.Hour-15*time.Minute), "booked", ChannelEmail)}, now)
	if len(plan) != 1 {
		t.Fatalf("15 min late should be dropped: %d", len(plan))
	}
	plan, _ = Plan(c, []Appointment{appt(apptA, now.Add(24*time.Hour-14*time.Minute), "booked", ChannelEmail)}, now)
	if len(plan) != 2 {
		t.Fatalf("14 min late should be kept: %d", len(plan))
	}
}

func TestKeys(t *testing.T) {
	start := time.Date(2026, 11, 24, 15, 0, 0, 0, time.UTC)
	k1 := key(apptA, start, ChannelEmail, time.Hour)
	if k1 != key(apptA, start.In(time.FixedZone("x", 3600)), ChannelEmail, time.Hour) {
		t.Fatal("the same instant in another zone must give the same key")
	}
	if len(k1) != 32 {
		t.Fatalf("key length %d, want 32 hex chars", len(k1))
	}
	for _, other := range []string{
		key(apptA, start.Add(time.Hour), ChannelEmail, time.Hour),
		key(apptB, start, ChannelEmail, time.Hour),
		key(apptA, start, ChannelSMS, time.Hour),
		key(apptA, start, ChannelEmail, 2*time.Hour),
	} {
		if other == k1 {
			t.Fatal("a changed input must change the key")
		}
	}
}

func TestDue(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	plan := []Reminder{{Key: "a", SendAt: now.Add(-time.Minute)}, {Key: "b", SendAt: now}, {Key: "c", SendAt: now.Add(time.Nanosecond)}}
	due := Due(plan, now)
	if len(due) != 2 || due[0].Key != "a" || due[1].Key != "b" {
		t.Fatalf("Due = %+v", due)
	}
	if got := Due(nil, now); got == nil || len(got) != 0 {
		t.Fatal("Due of nothing is empty, not nil")
	}
}

func TestReminderLogValue(t *testing.T) {
	r := Reminder{AppointmentID: apptA, ClientRef: client1, Channel: ChannelSMS, SendAt: time.Now(), Key: "k"}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("planned", slog.Any("reminder", r))
	if strings.Contains(buf.String(), client1) {
		t.Fatal("the client ref must stay out of logs")
	}
	if !strings.Contains(buf.String(), apptA) {
		t.Fatal("the appointment id should be logged")
	}
}
