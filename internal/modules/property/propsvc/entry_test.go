package propsvc

import (
	"context"
	"testing"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/notify"
)

// Entry notices: a scheduled visit on an occupied unit is noticed to every
// resident by email (consent or not) and by text when they agreed; a
// reschedule makes new keys; a vacant unit, an unscheduled request or a
// far-off visit makes none.
func TestPlanEntryNotices(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	job := authz.SystemJob{Name: "property_entry_notices"}
	r, err := f.svc.OpenRequest(ctx, desk, RequestInput{UnitID: w.unit.ID, Category: property.Plumbing, Priority: property.Normal, Summary: "SYNTH drip"})
	if err != nil {
		t.Fatal(err)
	}
	f.store.AddStaff(synthTenant, synthDesk)
	if _, err := f.svc.ApproveRequest(ctx, admin, r.ID, Assignee{UserID: synthDesk}); err != nil {
		t.Fatal(err)
	}
	if reqs, err := f.svc.PlanEntryNotices(ctx, job, synthTenant, synthNow); err != nil || len(reqs) != 0 {
		t.Fatalf("before scheduling %d %v", len(reqs), err)
	}
	visit := synthNow.Add(48 * time.Hour)
	if _, err := f.svc.MoveRequest(ctx, desk, r.ID, RequestMove{To: property.Scheduled, ScheduledFor: visit}); err != nil {
		t.Fatal(err)
	}
	if reqs, _ := f.svc.PlanEntryNotices(ctx, job, synthTenant, synthNow); len(reqs) != 0 {
		t.Error("noticed with no sender name")
	}
	f.cfg.c.SenderName = "SYNTH Mill Rentals"
	f.cfg.c.TimeZone = "Not/AZone"
	if _, err := f.svc.PlanEntryNotices(ctx, job, synthTenant, synthNow); err != ErrInvalid {
		t.Errorf("unknown zone: %v", err)
	}
	f.cfg.c.TimeZone = "UTC"
	reqs, err := f.svc.PlanEntryNotices(ctx, job, synthTenant, synthNow)
	// r1 has email and agreed to texts; r2 has email only and agreed to nothing.
	if err != nil || len(reqs) != 3 {
		t.Fatalf("notices %d %v: %+v", len(reqs), err, reqs)
	}
	got := map[string]bool{}
	for _, q := range reqs {
		got[q.ClientRef+"|"+string(q.Channel)] = true
		if q.TemplateID != TemplateEntryNotice || q.RefID != r.ID || q.Vars[notify.VarDate] != "Sunday, November 22" || q.Vars[notify.VarTime] != "4:00 PM" || len(q.Vars) != 3 {
			t.Errorf("request %+v", q)
		}
	}
	for _, want := range []string{EntryRefPrefix + w.r1.ID + "|email", EntryRefPrefix + w.r1.ID + "|sms", EntryRefPrefix + w.r2.ID + "|email"} {
		if !got[want] {
			t.Errorf("no notice %s", want)
		}
	}
	// The gateway's contacts give r2's email although r2 agreed to no
	// reminders, and still no text.
	c := ResidentContacts{Store: f.store}
	if to, err := c.Address(ctx, synthTenant, EntryRefPrefix+w.r2.ID, notify.ChannelEmail); err != nil || to != w.r2.Email {
		t.Errorf("entry email %q %v", to, err)
	}
	if _, err := c.Address(ctx, synthTenant, ResidentRefPrefix+w.r2.ID, notify.ChannelEmail); err != notify.ErrNoAddress {
		t.Errorf("reminder email without consent: %v", err)
	}
	if _, err := c.Address(ctx, synthTenant, w.r1.ID, notify.ChannelEmail); err != notify.ErrNoAddress {
		t.Errorf("a bare id has an address: %v", err)
	}
	if _, err := c.Address(ctx, synthTenant, EntryRefPrefix+w.r2.ID, notify.ChannelSMS); err != notify.ErrNoAddress {
		t.Errorf("entry text without consent: %v", err)
	}
	if _, err := c.Address(ctx, synthTenant, EntryRefPrefix+"not-an-id", notify.ChannelEmail); err != notify.ErrNoAddress {
		t.Errorf("bad entry ref: %v", err)
	}

	again, _ := f.svc.PlanEntryNotices(ctx, job, synthTenant, synthNow.Add(time.Hour))
	if len(again) != 3 || again[0].Key != reqs[0].Key {
		t.Error("the same visit made new keys")
	}
	if _, err := f.svc.MoveRequest(ctx, desk, r.ID, RequestMove{To: property.Scheduled, ScheduledFor: visit.Add(24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	moved, _ := f.svc.PlanEntryNotices(ctx, job, synthTenant, synthNow)
	if len(moved) != 3 || moved[0].Key == reqs[0].Key {
		t.Error("a moved visit kept its keys")
	}
	if far, _ := f.svc.PlanEntryNotices(ctx, job, synthTenant, synthNow.Add(-30*24*time.Hour)); len(far) != 0 {
		t.Error("noticed a visit beyond the horizon")
	}
	if past, _ := f.svc.PlanEntryNotices(ctx, job, synthTenant, synthNow.Add(10*24*time.Hour)); len(past) != 0 {
		t.Error("noticed a past visit")
	}
	if _, err := f.svc.EndLease(ctx, desk, w.lease.ID, date(2026, 11, 20)); err != nil {
		t.Fatal(err)
	}
	if vacant, _ := f.svc.PlanEntryNotices(ctx, job, synthTenant, synthNow); len(vacant) != 0 {
		t.Error("noticed a vacant unit")
	}
	if _, err := f.svc.PlanEntryNotices(ctx, authz.SystemJob{}, synthTenant, synthNow); err == nil {
		t.Error("planned without a job")
	}
	if !has(chain(t, f.log), ActionEntryNoticePlan, OutcomeAllowed) {
		t.Error("planner read not audited")
	}
}
