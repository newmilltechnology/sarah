package schedfixtures

import (
	"reflect"
	"testing"
	"time"

	"newmill-platform/internal/modules/scheduling"
)

var testRefs = []string{
	"11111111-1111-4111-8111-111111111111",
	"22222222-2222-4222-8222-222222222222",
	"33333333-3333-4333-8333-333333333333",
	"44444444-4444-4444-8444-444444444444",
	"55555555-5555-4555-8555-555555555555",
	"66666666-6666-4666-8666-666666666666",
	"77777777-7777-4777-8777-777777777777",
}

var testDay = time.Date(2026, time.November, 9, 0, 0, 0, 0, time.UTC)

const testTenant = "8a3c1e2f-4b5d-4c6a-9e7f-1a2b3c4d5e6f"
const testClinician = "4f2c8d1a-3b5e-4c7a-9d2e-1f3a5b7c9d0e"

func TestSameSeedGivesSameList(t *testing.T) {
	a := Day(42, testTenant, testClinician, testDay, testRefs)
	b := Day(42, testTenant, testClinician, testDay, testRefs)
	if !reflect.DeepEqual(a, b) {
		t.Fatal("same seed gave different appointment lists")
	}
}

func TestAppointmentsValidateAndAreSynthetic(t *testing.T) {
	appointments := Day(1, testTenant, testClinician, testDay, testRefs)
	if len(appointments) != 7 {
		t.Fatalf("Day returned %d appointments, want 7", len(appointments))
	}
	for i, a := range appointments {
		if err := a.Validate(); err != nil {
			t.Fatalf("appointment %d does not validate: %v", i, err)
		}
		if !a.Synthetic {
			t.Fatalf("appointment %d is not synthetic", i)
		}
		if a.TypeID != fixedTypeID {
			t.Fatalf("appointment %d type id = %q, want fixed synthetic id", i, a.TypeID)
		}
		if a.RoomID != "" || a.SeriesID != "" {
			t.Fatalf("appointment %d room or series id is not empty", i)
		}
	}
}

func TestAppointmentsDoNotOverlap(t *testing.T) {
	appointments := Day(1, testTenant, testClinician, testDay, testRefs)
	for i := 0; i < len(appointments); i++ {
		for j := i + 1; j < len(appointments); j++ {
			a, b := appointments[i], appointments[j]
			if a.Start.Before(b.End) && b.Start.Before(a.End) {
				t.Fatalf("appointments %d and %d overlap", i, j)
			}
		}
	}
}

func TestAllSixStatusesWithSevenRefs(t *testing.T) {
	appointments := Day(1, testTenant, testClinician, testDay, testRefs)
	seen := map[scheduling.Status]bool{}
	for _, a := range appointments {
		seen[a.Status] = true
	}
	for _, want := range []scheduling.Status{
		scheduling.Booked,
		scheduling.Confirmed,
		scheduling.Attended,
		scheduling.Cancelled,
		scheduling.LateCancelled,
		scheduling.NoShow,
	} {
		if !seen[want] {
			t.Fatalf("status %q is absent", want)
		}
	}
}

func TestFewerRefsGiveFewerAppointments(t *testing.T) {
	appointments := Day(1, testTenant, testClinician, testDay, testRefs[:3])
	if len(appointments) != 3 {
		t.Fatalf("Day with 3 refs returned %d appointments, want 3", len(appointments))
	}
	for i, a := range appointments {
		if a.CustomerRef != testRefs[i] {
			t.Fatalf("appointment %d client ref = %q, want %q", i, a.CustomerRef, testRefs[i])
		}
	}
}

func TestZeroRefsGiveNoAppointments(t *testing.T) {
	if appointments := Day(1, testTenant, testClinician, testDay, nil); len(appointments) != 0 {
		t.Fatalf("Day with no refs returned %d appointments, want 0", len(appointments))
	}
}
