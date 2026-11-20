package schedsvc

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/scheduling"
)

type zones map[string]string

func (z zones) ScheduleFor(ctx context.Context, tenantID, clinicianID string) (scheduling.Schedule, bool, error) {
	tz, ok := z[clinicianID]
	return scheduling.Schedule{TimeZone: tz}, ok, nil
}

func TestUpcomingForASystemJob(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, base)
	booked := newAppt(apptOwnID, clinOwnUser, activeClient, base.Add(time.Hour), scheduling.Booked, "")
	cancelled := newAppt(apptColleagueID, clinOtherUser, activeClient, base.Add(2*time.Hour), scheduling.Cancelled, "")
	later := newAppt(apptExistingID, clinOtherUser, activeClient, base.Add(48*time.Hour), scheduling.Booked, "")
	for _, a := range []scheduling.Appointment{booked, cancelled, later} {
		if err := f.store.Put(a); err != nil {
			t.Fatal(err)
		}
	}
	job := authz.SystemJob{Name: "reminders"}
	got, err := f.svc.Upcoming(ctx, job, tenantID, base, base.Add(24*time.Hour), zones{clinOwnUser: "America/Chicago"})
	if err != nil || len(got) != 1 || got[0].ID != apptOwnID || got[0].TimeZone != "America/Chicago" || got[0].ClientRef != activeClient {
		t.Fatalf("Upcoming = %+v, %v", got, err)
	}
	if _, err := f.svc.Upcoming(ctx, authz.SystemJob{}, tenantID, base, base.Add(time.Hour), zones{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no job = %v", err)
	}
	if _, err := f.svc.Upcoming(ctx, job, tenantID, base, base.Add(MaxListSpan+time.Hour), zones{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("too long = %v", err)
	}
	all, _ := f.auditStore.All(ctx, tenantID)
	if len(all) != 2 || all[0].Source != "system:reminders" || all[0].ActorUserID != "" || all[0].ObjectID != "all" {
		t.Fatalf("audit = %+v", all)
	}
	got, _ = f.svc.Upcoming(ctx, job, tenantID, base.Add(47*time.Hour), base.Add(49*time.Hour), zones{})
	if len(got) != 1 || got[0].TimeZone != "UTC" {
		t.Fatalf("no schedule = %+v", got)
	}
}
