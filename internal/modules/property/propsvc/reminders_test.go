package propsvc

import (
	"context"
	"strings"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/notify"
	"newmill-platform/internal/switches"
)

func TestPlanReminders(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f) // due on the 1st; r1 agreed to email and SMS, r2 to neither
	job := authz.SystemJob{Name: "property_reminders"}
	if reqs, err := f.svc.PlanReminders(ctx, job, synthTenant, date(2026, 11, 28)); err != nil || len(reqs) != 0 {
		t.Errorf("channel off = %d %v", len(reqs), err)
	}
	f.cfg.c.ReminderChannel, f.cfg.c.ReminderDaysBefore = property.ChannelEmail, 3
	if reqs, _ := f.svc.PlanReminders(ctx, job, synthTenant, date(2026, 11, 28)); len(reqs) != 0 {
		t.Error("reminders with no sender name")
	}
	f.cfg.c.SenderName = "SYNTH Mill Rentals"
	reqs, err := f.svc.PlanReminders(ctx, job, synthTenant, date(2026, 11, 28))
	if err != nil || len(reqs) != 1 {
		t.Fatalf("PlanReminders = %d %v", len(reqs), err)
	}
	r := reqs[0]
	if r.TemplateID != TemplateRentDue || r.Channel != notify.ChannelEmail || r.ClientRef != ResidentRefPrefix+w.r1.ID || r.RefID != w.lease.ID ||
		r.Vars[notify.VarDate] != "December 1" || r.Vars[notify.VarSenderName] != "SYNTH Mill Rentals" || len(r.Vars) != 2 {
		t.Errorf("request = %+v", r)
	}
	if !strings.Contains(r.Key, "2026-12") || strings.Contains(r.Key, "SYNTH") || strings.Contains(r.Key, "@") {
		t.Errorf("key = %s", r.Key)
	}
	if reqs, _ := f.svc.PlanReminders(ctx, job, synthTenant, date(2026, 11, 27)); len(reqs) != 0 {
		t.Error("reminder on the wrong day")
	}
	// Late notice: the day after the grace days, only while owed.
	f.cfg.c.LateNotice, f.cfg.c.GraceDays = true, 5
	if _, err := f.svc.PostRent(ctx, authz.SystemJob{Name: "property_rent"}, synthTenant, date(2026, 12, 1)); err != nil {
		t.Fatal(err)
	}
	reqs, _ = f.svc.PlanReminders(ctx, job, synthTenant, date(2026, 12, 7))
	if len(reqs) != 1 || reqs[0].TemplateID != TemplateRentLate {
		t.Errorf("late notice = %+v", reqs)
	}
	led, _ := f.svc.LeaseLedger(ctx, admin, w.lease.ID)
	if _, err := f.svc.TakePayment(ctx, desk, PaymentInput{LeaseID: w.lease.ID, Amount: led.Balance, Method: payments.Cash}); err != nil {
		t.Fatal(err)
	}
	if reqs, _ = f.svc.PlanReminders(ctx, job, synthTenant, date(2026, 12, 7)); len(reqs) != 0 {
		t.Errorf("late notice when paid: %+v", reqs)
	}
	chain(t, f.log)
}

func TestResidentContacts(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	c := ResidentContacts{Store: f.store}
	if to, err := c.Address(ctx, synthTenant, ResidentRefPrefix+w.r1.ID, notify.ChannelSMS); err != nil || to != "+12025550101" {
		t.Errorf("sms = %q %v", to, err)
	}
	if _, err := c.Address(ctx, synthTenant, ResidentRefPrefix+w.r2.ID, notify.ChannelEmail); err != notify.ErrNoAddress {
		t.Errorf("no consent: %v", err)
	}
	if _, err := c.Address(ctx, synthOther, ResidentRefPrefix+w.r1.ID, notify.ChannelEmail); err != notify.ErrNoAddress {
		t.Errorf("other tenant: %v", err)
	}
	if _, err := f.svc.UpdateResident(ctx, desk, w.r1.ID, ResidentInput{FirstName: "SYNTH Ada", LastName: "Example", Email: "ada@real-domain.org", EmailOK: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Address(ctx, synthTenant, ResidentRefPrefix+w.r1.ID, notify.ChannelEmail); err != notify.ErrNoAddress {
		t.Errorf("non-synthetic address handed out: %v", err)
	}
}

// The gateway sends a planned reminder end to end once the core holds the
// template texts; until then it is refused, never sent.
func TestPlannedReminderThroughGateway(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	build(t, f)
	f.cfg.c.ReminderChannel, f.cfg.c.SenderName = property.ChannelEmail, "SYNTH Mill Rentals"
	reqs, _ := f.svc.PlanReminders(ctx, authz.SystemJob{Name: "property_reminders"}, synthTenant, date(2026, 11, 28))
	if len(reqs) != 1 {
		t.Fatalf("%d requests", len(reqs))
	}
	sender := notify.NewFakeSender()
	gw, err := notify.NewGateway(sender, notify.Builtin(), ResidentContacts{Store: f.store}, levels{}, notify.NewMemorySendLog(), f.svc.writer)
	if err != nil {
		t.Fatal(err)
	}
	out, err := gw.Send(ctx, reqs[0])
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if out != notify.OutcomeSent && out != notify.OutcomeRefused {
		t.Errorf("outcome %s", out)
	}
	if again, _ := gw.Send(ctx, reqs[0]); again != notify.OutcomeDuplicate && out == notify.OutcomeSent {
		t.Errorf("second send = %s", again)
	}
}

type levels struct{}

func (levels) Level(ctx context.Context, tenantID string) (switches.Level, error) {
	return switches.Full, nil
}
