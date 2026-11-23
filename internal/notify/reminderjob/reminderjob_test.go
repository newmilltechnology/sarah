package reminderjob

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/clientrecord/clientapi"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/notify"
	"newmill-platform/internal/notify/reminders"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/tenants"
)

// Synthetic ids and addresses only.
const (
	tenant    = "00000000-0000-4000-8000-000000000001"
	appt1     = "00000000-0000-4000-8000-0000000000a1"
	client1   = "00000000-0000-4000-8000-0000000000c1"
	client2   = "00000000-0000-4000-8000-0000000000c2"
	clinician = "00000000-0000-4000-8000-0000000000d1"
	synthMail = "synth.one@example.com"
)

// now is Mon 23 Nov 2026 15:00 UTC; the appointment is 24h less 5 minutes
// later, so its 24-hour reminder became due 5 minutes ago.
var (
	now   = time.Date(2026, 11, 23, 15, 0, 0, 0, time.UTC)
	start = now.Add(24*time.Hour - 5*time.Minute)
)

type fakeSchedule struct {
	appts    []schedsvc.UpcomingAppt
	err      error
	jobs     []authz.SystemJob
	from, to time.Time
	zones    schedsvc.Zones
}

func (f *fakeSchedule) Upcoming(ctx context.Context, job authz.SystemJob, tenantID string, from, to time.Time, zones schedsvc.Zones) ([]schedsvc.UpcomingAppt, error) {
	f.jobs = append(f.jobs, job)
	f.from, f.to, f.zones = from, to, zones
	return f.appts, f.err
}

type zones struct{}

func (zones) ScheduleFor(ctx context.Context, tenantID, clinicianID string) (scheduling.Schedule, bool, error) {
	return scheduling.Schedule{}, false, nil
}

// fakeClients gives client1 an email address only.
type fakeClients struct {
	err  error
	jobs []authz.SystemJob
}

func (f *fakeClients) ReminderAddress(ctx context.Context, job authz.SystemJob, tenantID, clientID string, ch clientapi.Channel) (string, error) {
	f.jobs = append(f.jobs, job)
	if f.err != nil {
		return "", f.err
	}
	if clientID == client1 && ch == clientapi.ChannelEmail {
		return synthMail, nil
	}
	return "", clientapi.ErrNotFound
}

type rig struct {
	runner  *Runner
	sched   *fakeSchedule
	clients *fakeClients
	tenants *tenants.MemoryStore
	sender  *notify.FakeSender
	set     *settings.Settings
}

func newRig(t *testing.T, enabled bool) *rig {
	t.Helper()
	ctx := context.Background()
	reg := settings.NewRegistry()
	if err := reg.Register(reminders.Settings()...); err != nil {
		t.Fatal(err)
	}
	set := &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
	vals := map[string]string{
		reminders.KeyChannels: "email_and_sms", reminders.KeyQuietStart: "0", reminders.KeyQuietEnd: "0",
		reminders.KeySenderName: "SYNTH Clinic",
	}
	if enabled {
		vals[reminders.KeyEnabled] = "true"
	}
	for k, v := range vals {
		if err := set.Set(ctx, tenant, k, v, "test", now); err != nil {
			t.Fatalf("set %s: %v", k, err)
		}
	}
	ts := tenants.NewMemoryStore()
	if err := ts.Put(ctx, switches.Tenant{ID: tenant, HIPAACovered: true, Switches: switches.Defaults()}); err != nil {
		t.Fatal(err)
	}
	r := &rig{
		sched: &fakeSchedule{appts: []schedsvc.UpcomingAppt{{
			ID: appt1, ClientRef: client1, ClinicianID: clinician, Start: start,
			Status: scheduling.Booked, TimeZone: "America/Chicago",
		}}},
		clients: &fakeClients{},
		tenants: ts,
		sender:  notify.NewFakeSender(),
		set:     set,
	}
	runner, err := New(Deps{
		Schedule: r.sched, Zones: zones{}, Clients: r.clients, Tenants: ts, Settings: set,
		SendLog: notify.NewMemorySendLog(), Sender: r.sender, Templates: reminderTemplates(t),
		Audit: audit.NewWriter(audit.NewMemoryStore()), Clock: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	r.runner = runner
	return r
}

func TestRunSendsOnceInClinicianZone(t *testing.T) {
	r := newRig(t, true)
	ctx := context.Background()
	if err := r.runner.Run(ctx, tenant); err != nil {
		t.Fatalf("Run: %v", err)
	}
	sent := r.sender.Sent()
	if len(sent) != 1 {
		t.Fatalf("sent %d messages, want 1 (email; SMS has no address)", len(sent))
	}
	m := sent[0]
	if m.Channel != notify.ChannelEmail || m.To != synthMail || m.TenantID != tenant || m.RefID != appt1 {
		t.Fatalf("message %v not the expected email", m)
	}
	// 14:55 UTC on Tue 24 Nov is 8:55 am in Chicago.
	if !strings.Contains(m.Body, "Tue 24 Nov") || !strings.Contains(m.Body, "8:55 am") {
		t.Fatalf("body does not give the clinician-zone date and time")
	}
	if err := r.runner.Run(ctx, tenant); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if n := len(r.sender.Sent()); n != 1 {
		t.Fatalf("after a second run sent %d, want still 1", n)
	}
	for _, j := range append(r.sched.jobs, r.clients.jobs...) {
		if j.Name != Name || j.Source() != "system:reminders" {
			t.Fatalf("read made as %q, want the reminders job", j.Name)
		}
	}
	if r.sched.zones == nil {
		t.Fatal("zones not passed to Upcoming")
	}
	if !r.sched.from.Equal(now) || !r.sched.to.After(start) {
		t.Fatalf("read window [%v, %v) does not cover the appointment", r.sched.from, r.sched.to)
	}
}

func TestRunOffReadsNothing(t *testing.T) {
	r := newRig(t, false)
	if err := r.runner.Run(context.Background(), tenant); err != nil {
		t.Fatal(err)
	}
	if len(r.sched.jobs) != 0 || len(r.sender.Sent()) != 0 {
		t.Fatal("reminders off must read no appointments and send nothing")
	}
}

func TestRunScheduleErrorIsOpaque(t *testing.T) {
	r := newRig(t, true)
	r.sched.err = errors.New("detail that must not leak")
	err := r.runner.Run(context.Background(), tenant)
	if !errors.Is(err, ErrRun) || strings.Contains(err.Error(), "leak") {
		t.Fatalf("Run error = %v, want bare ErrRun", err)
	}
}

func TestRunClientErrorSendsNothingAndRetries(t *testing.T) {
	r := newRig(t, true)
	r.clients.err = errors.New("store down")
	if err := r.runner.Run(context.Background(), tenant); err != nil {
		t.Fatalf("a failed send is counted, not a run error: %v", err)
	}
	if len(r.sender.Sent()) != 0 {
		t.Fatal("sent with no address")
	}
	r.clients.err = nil
	if err := r.runner.Run(context.Background(), tenant); err != nil {
		t.Fatal(err)
	}
	if len(r.sender.Sent()) != 1 {
		t.Fatal("a failed send must be tried again on the next run")
	}
}

func TestRunUnknownTenantSwitchesSendsNothing(t *testing.T) {
	r := newRig(t, true)
	r.runner, _ = New(Deps{
		Schedule: r.sched, Zones: zones{}, Clients: r.clients, Tenants: tenants.NewMemoryStore(), Settings: r.set,
		SendLog: notify.NewMemorySendLog(), Sender: r.sender, Templates: reminderTemplates(t),
		Audit: audit.NewWriter(audit.NewMemoryStore()), Clock: func() time.Time { return now },
	})
	if err := r.runner.Run(context.Background(), tenant); err != nil {
		t.Fatal(err)
	}
	if len(r.sender.Sent()) != 0 {
		t.Fatal("must not send when the content level cannot be read")
	}
}

func TestNewMissingDependency(t *testing.T) {
	if _, err := New(Deps{}); !errors.Is(err, ErrMissingDependency) {
		t.Fatalf("New(empty) = %v", err)
	}
}

func TestAppointmentsAdapterCapsSpan(t *testing.T) {
	f := &fakeSchedule{}
	a := appointments{s: f, zones: zones{}, job: authz.SystemJob{Name: Name}}
	if _, err := a.Upcoming(context.Background(), tenant, now, now.Add(90*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := f.to.Sub(f.from); got != schedsvc.MaxListSpan {
		t.Fatalf("span %v, want capped at %v", got, schedsvc.MaxListSpan)
	}
}

func TestContactsAdapter(t *testing.T) {
	c := contacts{c: &fakeClients{}, job: authz.SystemJob{Name: Name}}
	ctx := context.Background()
	if _, err := c.Address(ctx, tenant, client1, notify.Channel("fax")); !errors.Is(err, notify.ErrNoAddress) {
		t.Fatalf("unknown channel: %v", err)
	}
	if _, err := c.Address(ctx, tenant, client2, notify.ChannelEmail); !errors.Is(err, notify.ErrNoAddress) {
		t.Fatalf("not found must map to ErrNoAddress: %v", err)
	}
	if addr, err := c.Address(ctx, tenant, client1, notify.ChannelEmail); err != nil || addr != synthMail {
		t.Fatalf("Address = %q, %v", addr, err)
	}
}

func TestLevelsAdapter(t *testing.T) {
	ts := tenants.NewMemoryStore()
	ctx := context.Background()
	if err := ts.Put(ctx, switches.Tenant{ID: tenant, Switches: switches.Set{NotificationContent: switches.Lower}}); err != nil {
		t.Fatal(err)
	}
	if lv, err := (levels{ts}).Level(ctx, tenant); err != nil || lv != switches.Lower {
		t.Fatalf("Level = %v, %v", lv, err)
	}
}

func TestJobMissingDepsHasNoRun(t *testing.T) {
	j := Job(nil, server.Deps{}, nil, nil, nil, nil, nil)
	if j.Name != Name || j.Every != Every || j.Run != nil {
		t.Fatalf("Job with nothing wired = %+v, want named job with no Run", j)
	}
	if Every < server.MinJobInterval {
		t.Fatalf("Every %v is under the server minimum %v", Every, server.MinJobInterval)
	}
}

func reminderTemplates(t *testing.T) *notify.Registry {
	t.Helper()
	r := notify.NewRegistry()
	if err := r.Register(reminders.Templates()...); err != nil {
		t.Fatal(err)
	}
	r.Freeze()
	return r
}
