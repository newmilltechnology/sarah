package remindrun

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/notify"
	"newmill-platform/internal/notify/reminders"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

const (
	tenant  = "00000000-0000-4000-8000-000000000001"
	apptA   = "00000000-0000-4000-8000-0000000000a1"
	apptB   = "00000000-0000-4000-8000-0000000000b2"
	client1 = "00000000-0000-4000-8000-0000000000c1"
	client2 = "00000000-0000-4000-8000-0000000000c2"
)

type fakeAppts struct {
	list     []reminders.Appointment
	err      error
	from, to time.Time
}

func (f *fakeAppts) Upcoming(ctx context.Context, tenantID string, from, to time.Time) ([]reminders.Appointment, error) {
	f.from, f.to = from, to
	out := make([]reminders.Appointment, len(f.list))
	copy(out, f.list)
	return out, f.err
}

type fakeConfigs struct {
	cfg reminders.Config
	err error
}

func (f fakeConfigs) Load(ctx context.Context, tenantID string) (reminders.Config, error) {
	return f.cfg, f.err
}

// contacts allows client1 email only, like a client whose preferences say
// email and not SMS.
type contacts struct{}

func (contacts) Address(ctx context.Context, tenantID, clientRef string, c notify.Channel) (string, error) {
	if clientRef == client1 && c == notify.ChannelEmail {
		return "synth.one@example.com", nil
	}
	return "", notify.ErrNoAddress
}

type full struct{}

func (full) Level(ctx context.Context, tenantID string) (switches.Level, error) {
	return switches.Full, nil
}

func cfgOn() reminders.Config {
	c := reminders.Defaults()
	c.Enabled = true
	c.SenderName = "SYNTH Clinic"
	c.Channels = []reminders.Channel{reminders.ChannelEmail, reminders.ChannelSMS}
	c.Offsets = []time.Duration{24 * time.Hour, 2 * time.Hour}
	c.QuietStart, c.QuietEnd = 0, 0
	return c
}

type rig struct {
	runner *Runner
	appts  *fakeAppts
	sender *notify.FakeSender
	chain  *audit.MemoryStore
}

func newRig(t *testing.T, cfg fakeConfigs, list []reminders.Appointment) rig {
	t.Helper()
	r := rig{appts: &fakeAppts{list: list}, sender: notify.NewFakeSender(), chain: audit.NewMemoryStore()}
	tmpl := notify.NewRegistry()
	if err := tmpl.Register(reminders.Templates()...); err != nil {
		t.Fatal(err)
	}
	gw, err := notify.NewGateway(r.sender, tmpl, contacts{}, full{}, notify.NewMemorySendLog(), audit.NewWriter(r.chain))
	if err != nil {
		t.Fatal(err)
	}
	r.runner, err = New(r.appts, cfg, gw)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestNewNeedsEverything(t *testing.T) {
	if _, err := New(nil, fakeConfigs{}, nil); !errors.Is(err, ErrMissingDependency) {
		t.Fatal("nil dependencies must be refused")
	}
}

func TestRunSendsDueReminders(t *testing.T) {
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Skip("no zone data")
	}
	now := time.Date(2026, 11, 23, 15, 10, 0, 0, chicago)
	list := []reminders.Appointment{
		// Due now: 24h reminder at 15:00 today, 10 min ago.
		{ID: apptA, ClientRef: client1, Start: time.Date(2026, 11, 24, 15, 0, 0, 0, chicago), Status: "booked", TimeZone: "America/Chicago"},
		// Not due yet: 24h reminder tomorrow.
		{ID: apptB, ClientRef: client2, Start: time.Date(2026, 11, 25, 15, 0, 0, 0, chicago), Status: "confirmed", TimeZone: "America/Chicago"},
	}
	r := newRig(t, fakeConfigs{cfg: cfgOn()}, list)
	rep, err := r.runner.Run(context.Background(), tenant, now)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Due != 2 || rep.Outcomes[notify.OutcomeSent] != 1 || rep.Outcomes[notify.OutcomeNoAddress] != 1 {
		t.Fatalf("report %+v", rep)
	}
	sent := r.sender.Sent()
	if len(sent) != 1 || sent[0].RefID != apptA || sent[0].Channel != notify.ChannelEmail {
		t.Fatalf("sent %v", sent)
	}
	if !strings.Contains(sent[0].Body, "Tue 24 Nov at 3:00 pm") || !strings.Contains(sent[0].Body, "SYNTH Clinic") {
		t.Fatal("the reminder must carry the local date and time and the sender name")
	}
	if !r.appts.from.Equal(now) || r.appts.to.Sub(now) != 48*time.Hour {
		t.Fatalf("read window %v to %v", r.appts.from, r.appts.to)
	}

	// A second run at the same moment sends nothing new.
	rep, err = r.runner.Run(context.Background(), tenant, now)
	if err != nil || rep.Outcomes[notify.OutcomeDuplicate] != 2 || len(r.sender.Sent()) != 1 {
		t.Fatalf("second run %+v %v", rep, err)
	}
	evs, _ := r.chain.All(context.Background(), tenant)
	if ok, _ := audit.Verify(evs); !ok || len(evs) != 2 {
		t.Fatalf("audit: %d events", len(evs))
	}
}

func TestRunOff(t *testing.T) {
	r := newRig(t, fakeConfigs{cfg: reminders.Defaults()}, nil)
	rep, err := r.runner.Run(context.Background(), tenant, time.Now())
	if err != nil || !rep.Off || rep.Due != 0 {
		t.Fatalf("off: %+v %v", rep, err)
	}
	if !r.appts.from.IsZero() {
		t.Fatal("an off clinic's appointments must not be read")
	}
}

func TestRunErrors(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, fakeConfigs{err: errors.New("synthetic")}, nil)
	_, err := r.runner.Run(ctx, tenant, time.Now())
	var ce *phiguard.ClientError
	if !errors.As(err, &ce) || ce.Code != phiguard.ErrInternal {
		t.Fatalf("settings error: %v", err)
	}
	r = newRig(t, fakeConfigs{cfg: cfgOn()}, nil)
	r.appts.err = errors.New("synthetic")
	if _, err := r.runner.Run(ctx, tenant, time.Now()); !errors.As(err, &ce) || strings.Contains(err.Error(), "synthetic") {
		t.Fatalf("read error: %v", err)
	}
	bad := cfgOn()
	bad.Offsets = nil
	r = newRig(t, fakeConfigs{cfg: bad}, nil)
	if _, err := r.runner.Run(ctx, tenant, time.Now()); !errors.As(err, &ce) {
		t.Fatalf("invalid settings: %v", err)
	}
}
