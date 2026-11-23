package videovisits

import (
	"testing"
	"time"
)

func TestCanOpen(t *testing.T) {
	start := time.Date(2026, 3, 2, 15, 0, 0, 0, time.UTC)
	end := start.Add(50 * time.Minute)
	early := 15 * time.Minute
	ns := time.Nanosecond
	cases := []struct {
		name string
		now  time.Time
		want bool
	}{
		{"just before the early mark", start.Add(-early - ns), false},
		{"at the early mark", start.Add(-early), true},
		{"just after the early mark", start.Add(-early + ns), true},
		{"at start", start, true},
		{"just before end", end.Add(-ns), true},
		{"at end", end, false},
		{"just after end", end.Add(ns), false},
	}
	for _, c := range cases {
		if got := CanOpen(start, end, c.now, early); got != c.want {
			t.Errorf("%s: CanOpen = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestCanOpenNegativeEarlyIsZero(t *testing.T) {
	start := time.Date(2026, 3, 2, 15, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	if CanOpen(start, end, start.Add(-time.Nanosecond), -time.Hour) {
		t.Error("negative early opened before start")
	}
	if !CanOpen(start, end, start, -time.Hour) {
		t.Error("negative early refused at start")
	}
}

func TestCanOpenZonesAreInstants(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no time zone database")
	}
	start := time.Date(2026, 3, 2, 15, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	now := start.Add(-DefaultEarly).In(ny)
	if !CanOpen(start.In(ny), end, now, DefaultEarly) {
		t.Error("the same instant in another zone was refused")
	}
}
