package serverwire

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/modules/scheduling"
)

type fakeAppts struct {
	a   scheduling.Appointment
	ok  bool
	err error
}

func (f fakeAppts) Get(ctx context.Context, tenantID, apptID string) (scheduling.Appointment, bool, error) {
	return f.a, f.ok, f.err
}

func TestVideoVisitsAppointments(t *testing.T) {
	start := time.Date(2026, 11, 20, 18, 0, 0, 0, time.UTC)
	base := scheduling.Appointment{
		ID: "7777aaaa-7777-4777-8777-77777777abcd", TenantID: "11111111-1111-4111-8111-111111111111",
		ClinicianID: "33333333-3333-4333-8333-333333333333", ClientRef: "66666666-6666-4666-8666-666666666666",
		Start: start, End: start.Add(50 * time.Minute), Synthetic: true,
	}
	for _, c := range []struct {
		status   scheduling.Status
		bookable bool
	}{
		{scheduling.Booked, true}, {scheduling.Confirmed, true},
		{scheduling.Cancelled, false}, {scheduling.LateCancelled, false},
		{scheduling.NoShow, false}, {scheduling.Attended, false},
	} {
		a := base
		a.Status = c.status
		got, ok, err := telehealthAppointments{fakeAppts{a: a, ok: true}}.Appointment(context.Background(), a.TenantID, a.ID)
		if err != nil || !ok {
			t.Fatalf("%s: %v %v", c.status, ok, err)
		}
		if got.Bookable != c.bookable || got.ID != a.ID || got.TenantID != a.TenantID || got.HostID != a.ClinicianID ||
			got.GuestRef != a.ClientRef || !got.Start.Equal(a.Start) || !got.End.Equal(a.End) || !got.Synthetic {
			t.Fatalf("%s: mapped wrong", c.status)
		}
	}
	if _, ok, err := (telehealthAppointments{fakeAppts{}}).Appointment(context.Background(), "", ""); ok || err != nil {
		t.Fatal("missing appointment should be not found, no error")
	}
	boom := errors.New("store failed")
	if _, ok, err := (telehealthAppointments{fakeAppts{ok: true, err: boom}}).Appointment(context.Background(), "", ""); ok || !errors.Is(err, boom) {
		t.Fatal("store error should pass through, not found")
	}
}

func TestClinicalVideoWordsAreValid(t *testing.T) {
	if !clinicalVideoWords.Valid() {
		t.Fatal("the clinical words would fall back to the neutral ones")
	}
}
