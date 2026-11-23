package messaging_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/modules/messaging"
	"newmill-platform/internal/notify"
	"newmill-platform/internal/switches"
)

type contacts map[string]string // customer -> synthetic email

func (c contacts) Address(ctx context.Context, tenantID, clientRef string, ch notify.Channel) (string, error) {
	if a, ok := c[clientRef]; ok && ch == notify.ChannelEmail {
		return a, nil
	}
	return "", notify.ErrNoAddress
}

type fullLevel struct{}

func (fullLevel) Level(ctx context.Context, tenantID string) (switches.Level, error) {
	return switches.Full, nil
}

func newAlerts(t *testing.T, f *fixture) (*messaging.Alerts, *notify.FakeSender) {
	t.Helper()
	reg := notify.NewRegistry()
	if err := reg.Register(messaging.Templates()...); err != nil {
		t.Fatal(err)
	}
	reg.Freeze()
	fs := notify.NewFakeSender()
	gw, err := notify.NewGateway(fs, reg, contacts{f.cust: "synth.customer@example.com"}, fullLevel{},
		notify.NewMemorySendLog(), audit.NewWriter(f.chain))
	if err != nil {
		t.Fatal(err)
	}
	return &messaging.Alerts{Store: f.store, Gateway: gw, Settings: f.set, Template: messaging.TemplateID, Clock: f.clock}, fs
}

func TestAlertsQuietPeriodOncePerMessageAndRetry(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, fs := newAlerts(t, f)
	c, _ := f.start(t, f.desk, f.cust)

	f.advance(5 * time.Minute)
	if err := a.Run(ctx, f.tenant); err != nil || len(fs.Sent()) != 0 {
		t.Fatalf("inside the quiet period: sent %d, %v", len(fs.Sent()), err)
	}
	f.advance(6 * time.Minute)
	if err := a.Run(ctx, f.tenant); err != nil || len(fs.Sent()) != 1 {
		t.Fatalf("after the quiet period: sent %d, %v", len(fs.Sent()), err)
	}
	m := fs.Sent()[0]
	if strings.Contains(m.Body, "SYNTH Hello") || strings.Contains(m.Subject, "paperwork") ||
		!strings.Contains(m.Body, "Your provider") {
		t.Fatal("the alert carries message content or lacks the sender name")
	}
	if err := a.Run(ctx, f.tenant); err != nil || len(fs.Sent()) != 1 {
		t.Fatalf("second run sent again: %d", len(fs.Sent()))
	}

	// A customer reply raises no alert to the customer.
	who := messaging.Customer{TenantID: f.tenant, CustomerID: f.cust}
	if _, err := f.svc.CustomerReply(ctx, who, c.ID, "SYNTH Thanks"); err != nil {
		t.Fatal(err)
	}
	f.advance(11 * time.Minute)
	if err := a.Run(ctx, f.tenant); err != nil || len(fs.Sent()) != 1 {
		t.Fatalf("customer reply alerted: %d", len(fs.Sent()))
	}

	// A new staff message is alerted; a failed send is tried again.
	if _, _, err := f.svc.Post(ctx, f.desk, c.ID, messaging.PostReq{Body: "SYNTH See you then."}); err != nil {
		t.Fatal(err)
	}
	f.advance(11 * time.Minute)
	fs.FailNext()
	if err := a.Run(ctx, f.tenant); err == nil || len(fs.Sent()) != 1 {
		t.Fatalf("failed send: sent %d, err %v", len(fs.Sent()), err)
	}
	if err := a.Run(ctx, f.tenant); err != nil || len(fs.Sent()) != 2 {
		t.Fatalf("retry: sent %d, %v", len(fs.Sent()), err)
	}
}

func TestAlertsNoAddressMovesOn(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, fs := newAlerts(t, f)
	f.start(t, f.desk, f.cust2) // no address on file
	f.advance(11 * time.Minute)
	if err := a.Run(ctx, f.tenant); err != nil || len(fs.Sent()) != 0 {
		t.Fatalf("no address: sent %d, %v", len(fs.Sent()), err)
	}
	if due, _ := f.store.DueAlerts(ctx, f.tenant, f.clock()); len(due) != 0 {
		t.Fatal("a no-address alert stays due forever")
	}
}

func TestAlertsRefuseWithoutDeps(t *testing.T) {
	if err := (&messaging.Alerts{}).Run(context.Background(), "t"); err == nil {
		t.Fatal("Run with no deps succeeded")
	}
}
