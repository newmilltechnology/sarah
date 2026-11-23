package propsvc

import (
	"context"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/notify"
	"newmill-platform/internal/switches"
)

type fullLevels struct{}

func (fullLevels) Level(context.Context, string) (switches.Level, error) { return switches.Full, nil }

// The planned entry notices go through the core gateway on the core
// template: each is sent once, carries the date and the business's name and
// no resident's name, and a second run sends nothing.
func TestEntryNoticesSend(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	f.cfg.c.SenderName = "SYNTH Mill Rentals"
	f.cfg.c.TimeZone = "UTC"
	r, err := f.svc.OpenRequest(ctx, desk, RequestInput{UnitID: w.unit.ID, Category: property.Plumbing, Priority: property.Normal, Summary: "SYNTH drip"})
	if err != nil {
		t.Fatal(err)
	}
	f.store.AddStaff(synthTenant, synthDesk)
	if _, err := f.svc.ApproveRequest(ctx, admin, r.ID, Assignee{UserID: synthDesk}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.MoveRequest(ctx, desk, r.ID, RequestMove{To: property.Scheduled, ScheduledFor: synthNow.Add(48 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	sender := notify.NewFakeSender()
	gw, err := notify.NewGateway(sender, notify.Builtin(), ResidentContacts{Store: f.store}, fullLevels{}, notify.NewMemorySendLog(), audit.NewWriter(audit.NewMemoryStore()))
	if err != nil {
		t.Fatal(err)
	}
	job := authz.SystemJob{Name: "property_send"}
	for run := 0; run < 2; run++ {
		reqs, err := f.svc.PlanEntryNotices(ctx, job, synthTenant, synthNow)
		if err != nil || len(reqs) != 3 {
			t.Fatalf("run %d: %d %v", run, len(reqs), err)
		}
		for _, q := range reqs {
			out, err := gw.Send(ctx, q)
			want := notify.OutcomeSent
			if run == 1 {
				want = notify.OutcomeDuplicate
			}
			if err != nil || out != want {
				t.Errorf("run %d %s: %s %v", run, q.Channel, out, err)
			}
		}
	}
	sent := sender.Sent()
	if len(sent) != 3 {
		t.Fatalf("sent %d", len(sent))
	}
	for _, m := range sent {
		if m.TemplateID != string(notify.TemplatePropertyEntryNotice) || !strings.Contains(m.Body, "November 22 at 4:00 PM") || !strings.Contains(m.Body, "SYNTH Mill Rentals") {
			t.Errorf("message %s %s", m.TemplateID, m.Channel)
		}
		for _, name := range []string{w.r1.FirstName, w.r1.LastName, w.r2.FirstName, w.r2.LastName} {
			if name != "" && strings.Contains(m.Subject+m.Body, name) {
				t.Error("a resident's name in an entry notice")
			}
		}
	}
}
