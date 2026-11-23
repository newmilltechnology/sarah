package notify

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

const synthClient = "00000000-0000-4000-8000-0000000000c1"

type fakeContacts struct {
	addr map[Channel]string
	err  error
}

func (f fakeContacts) Address(ctx context.Context, tenantID, clientRef string, c Channel) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	a, ok := f.addr[c]
	if !ok {
		return "", ErrNoAddress
	}
	return a, nil
}

type fakeLevels struct {
	level switches.Level
	err   error
}

func (f fakeLevels) Level(ctx context.Context, tenantID string) (switches.Level, error) {
	return f.level, f.err
}

type failingLog struct{}

func (*failingLog) Claim(ctx context.Context, tenantID, key string) (bool, error) {
	return false, errors.New("synthetic store failure")
}

func (*failingLog) Finish(ctx context.Context, tenantID, key string, outcome Outcome, providerMessageID string) error {
	return nil
}

// testTemplate is a reminder registered the way a module registers its own,
// with a staff name only the Lower texts carry.
const testTemplate TemplateID = "test.reminder"

func testTemplates(t *testing.T) *Registry {
	t.Helper()
	r := NewRegistry()
	err := r.Register(Template{ID: testTemplate,
		Vars: []Var{{Name: "sender_name", Class: phiguard.P0}, {Name: "date", Class: phiguard.P1},
			{Name: "time", Class: phiguard.P1}, {Name: "staff_name", Class: phiguard.P1, LowerOnly: true}},
		Texts: []Text{
			{Channel: ChannelEmail, Level: switches.Full, Subject: "Reminder", Body: "{{sender_name}}: {{date}} at {{time}}."},
			{Channel: ChannelEmail, Level: switches.Lower, Subject: "Reminder", Body: "{{sender_name}}: {{date}} at {{time}} with {{staff_name}}."},
			{Channel: ChannelSMS, Level: switches.Full, Body: "{{sender_name}}: {{date}} at {{time}}."},
			{Channel: ChannelSMS, Level: switches.Lower, Body: "{{sender_name}}: {{date}} at {{time}} with {{staff_name}}."},
		}})
	if err != nil {
		t.Fatal(err)
	}
	r.Freeze()
	return r
}

func testFullVars() map[string]string {
	return map[string]string{VarSenderName: "SYNTH Clinic", VarDate: "Tue 24 Nov", VarTime: "3:00 pm"}
}

func testLowerVars() map[string]string {
	v := testFullVars()
	v["staff_name"] = "SYNTH Clinician"
	return v
}

type rig struct {
	gw     *Gateway
	sender *FakeSender
	log    *MemorySendLog
	chain  *audit.MemoryStore
}

func newRig(t *testing.T, c Contacts, l ContentLevels) rig {
	t.Helper()
	r := rig{sender: NewFakeSender(), log: NewMemorySendLog(), chain: audit.NewMemoryStore()}
	gw, err := NewGateway(r.sender, testTemplates(t), c, l, r.log, audit.NewWriter(r.chain))
	if err != nil {
		t.Fatal(err)
	}
	r.gw = gw
	return r
}

func bothAddrs() fakeContacts {
	return fakeContacts{addr: map[Channel]string{ChannelEmail: synthEmail, ChannelSMS: synthPhone}}
}

func reminderReq(c Channel, key string) Request {
	return Request{
		TenantID: synthTenant, TemplateID: testTemplate, Channel: c,
		ClientRef: synthClient, RefType: "appointment", RefID: synthAppt, Key: key,
		Vars: testLowerVars(),
	}
}

func (r rig) events(t *testing.T) []audit.Event {
	t.Helper()
	evs, err := r.chain.All(context.Background(), synthTenant)
	if err != nil {
		t.Fatal(err)
	}
	if ok, bad := audit.Verify(evs); !ok {
		t.Fatalf("audit chain breaks at %d", bad)
	}
	return evs
}

func TestNewGatewayNeedsEverything(t *testing.T) {
	if _, err := NewGateway(nil, testTemplates(t), bothAddrs(), fakeLevels{}, NewMemorySendLog(), audit.NewWriter(audit.NewMemoryStore())); !errors.Is(err, ErrMissingDependency) {
		t.Fatal("nil sender must be refused")
	}
	if _, err := NewGateway(NewFakeSender(), testTemplates(t), bothAddrs(), fakeLevels{}, NewMemorySendLog(), nil); !errors.Is(err, ErrMissingDependency) {
		t.Fatal("nil audit writer must be refused")
	}
	if _, err := NewGateway(NewFakeSender(), nil, bothAddrs(), fakeLevels{}, NewMemorySendLog(), audit.NewWriter(audit.NewMemoryStore())); !errors.Is(err, ErrMissingDependency) {
		t.Fatal("nil templates must be refused")
	}
}

func TestGatewaySendsMinimumContentAtFull(t *testing.T) {
	r := newRig(t, bothAddrs(), fakeLevels{level: switches.Full})
	out, err := r.gw.Send(context.Background(), reminderReq(ChannelSMS, "k1"))
	if err != nil || out != OutcomeSent {
		t.Fatalf("outcome %s err %v", out, err)
	}
	sent := r.sender.Sent()
	if len(sent) != 1 {
		t.Fatalf("sent %d", len(sent))
	}
	if strings.Contains(sent[0].Body, "SYNTH Clinician") {
		t.Fatal("the clinician's name must not appear at the Full level")
	}
	if sent[0].To != synthPhone || sent[0].RefID != synthAppt {
		t.Fatal("wrong address or ref")
	}
	e, _ := r.log.Entry(synthTenant, "k1")
	if !e.Finished || e.Outcome != OutcomeSent || e.ProviderMessageID != "fake-1" {
		t.Fatalf("send log entry %+v", e)
	}
	evs := r.events(t)
	if len(evs) != 1 || evs[0].Action != AuditActionSend || evs[0].ObjectType != "appointment" ||
		evs[0].ObjectID != synthAppt || evs[0].Outcome != string(OutcomeSent) {
		t.Fatalf("audit event %+v", evs)
	}
}

func TestGatewayLowerAddsStaffName(t *testing.T) {
	r := newRig(t, bothAddrs(), fakeLevels{level: switches.Lower})
	if out, err := r.gw.Send(context.Background(), reminderReq(ChannelEmail, "k1")); err != nil || out != OutcomeSent {
		t.Fatalf("outcome %s err %v", out, err)
	}
	if !strings.Contains(r.sender.Sent()[0].Body, "SYNTH Clinician") {
		t.Fatal("Lower should carry the clinician's name")
	}
}

func TestGatewayLowerWithoutStaffNameFallsBack(t *testing.T) {
	r := newRig(t, bothAddrs(), fakeLevels{level: switches.Lower})
	req := reminderReq(ChannelSMS, "k1")
	req.Vars = testFullVars()
	if out, err := r.gw.Send(context.Background(), req); err != nil || out != OutcomeSent {
		t.Fatalf("outcome %s err %v", out, err)
	}
	if strings.Contains(r.sender.Sent()[0].Body, " with ") {
		t.Fatal("without a clinician name the Full text is used")
	}
}

func TestGatewaySendsOnce(t *testing.T) {
	r := newRig(t, bothAddrs(), fakeLevels{})
	ctx := context.Background()
	var wg sync.WaitGroup
	outs := make([]Outcome, 20)
	for i := range outs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			outs[i], _ = r.gw.Send(ctx, reminderReq(ChannelEmail, "same"))
		}(i)
	}
	wg.Wait()
	sent := 0
	for _, o := range outs {
		if o == OutcomeSent {
			sent++
		} else if o != OutcomeDuplicate {
			t.Fatalf("unexpected outcome %s", o)
		}
	}
	if sent != 1 || len(r.sender.Sent()) != 1 || len(r.events(t)) != 1 {
		t.Fatalf("sent %d times, %d messages, want once", sent, len(r.sender.Sent()))
	}
}

func TestGatewayOutcomes(t *testing.T) {
	ctx := context.Background()

	r := newRig(t, fakeContacts{addr: map[Channel]string{ChannelEmail: synthEmail}}, fakeLevels{})
	if out, err := r.gw.Send(ctx, reminderReq(ChannelSMS, "k")); err != nil || out != OutcomeNoAddress {
		t.Fatalf("no address: %s %v", out, err)
	}

	r = newRig(t, fakeContacts{addr: map[Channel]string{ChannelEmail: "someone@gmail.com"}}, fakeLevels{})
	if out, err := r.gw.Send(ctx, reminderReq(ChannelEmail, "k")); err != nil || out != OutcomeRefused {
		t.Fatalf("real-looking address: %s %v", out, err)
	}

	r = newRig(t, bothAddrs(), fakeLevels{})
	bad := reminderReq(ChannelEmail, "k")
	bad.Vars = map[string]string{VarSenderName: "SYNTH Clinic"}
	if out, err := r.gw.Send(ctx, bad); err != nil || out != OutcomeRefused {
		t.Fatalf("missing vars: %s %v", out, err)
	}

	r = newRig(t, bothAddrs(), fakeLevels{err: errors.New("synthetic")})
	if out, _ := r.gw.Send(ctx, reminderReq(ChannelEmail, "k")); out != OutcomeFailed {
		t.Fatalf("level error: %s", out)
	}

	r = newRig(t, fakeContacts{err: errors.New("synthetic")}, fakeLevels{})
	if out, _ := r.gw.Send(ctx, reminderReq(ChannelEmail, "k")); out != OutcomeFailed {
		t.Fatalf("contacts error: %s", out)
	}

	// A failed send may be tried again under the same key.
	r = newRig(t, bothAddrs(), fakeLevels{})
	r.sender.FailNext()
	if out, _ := r.gw.Send(ctx, reminderReq(ChannelEmail, "k")); out != OutcomeFailed {
		t.Fatalf("sender failure: %s", out)
	}
	if out, _ := r.gw.Send(ctx, reminderReq(ChannelEmail, "k")); out != OutcomeSent {
		t.Fatalf("retry after failure: %s", out)
	}
	if out, _ := r.gw.Send(ctx, reminderReq(ChannelEmail, "k")); out != OutcomeDuplicate {
		t.Fatalf("after a send: %s", out)
	}
	evs := r.events(t)
	if len(evs) != 2 || evs[0].Outcome != "failed" || evs[1].Outcome != "sent" {
		t.Fatalf("audit %+v", evs)
	}
}

func TestGatewayBadRequests(t *testing.T) {
	r := newRig(t, bothAddrs(), fakeLevels{})
	ctx := context.Background()
	for name, mutate := range map[string]func(*Request){
		"no tenant": func(q *Request) { q.TenantID = "" },
		"no client": func(q *Request) { q.ClientRef = "" },
		"no ref":    func(q *Request) { q.RefID = "" },
		"no type":   func(q *Request) { q.RefType = "" },
		"no key":    func(q *Request) { q.Key = "" },
		"no tmpl":   func(q *Request) { q.TemplateID = "" },
		"bad chan":  func(q *Request) { q.Channel = "fax" },
	} {
		q := reminderReq(ChannelEmail, "k")
		mutate(&q)
		if _, err := r.gw.Send(ctx, q); !errors.Is(err, ErrInvalidMessage) {
			t.Errorf("%s: err %v", name, err)
		}
	}
	if len(r.sender.Sent()) != 0 {
		t.Fatal("a bad request must send nothing")
	}

	gw, _ := NewGateway(NewFakeSender(), testTemplates(t), bothAddrs(), fakeLevels{}, &failingLog{}, audit.NewWriter(audit.NewMemoryStore()))
	_, err := gw.Send(ctx, reminderReq(ChannelEmail, "k"))
	var ce *phiguard.ClientError
	if !errors.As(err, &ce) || ce.Code != phiguard.ErrInternal || strings.Contains(err.Error(), "synthetic") {
		t.Fatalf("send log failure: %v", err)
	}
}

func TestGatewayAuditCarriesNoPHI(t *testing.T) {
	r := newRig(t, bothAddrs(), fakeLevels{level: switches.Lower})
	ctx := context.Background()
	r.gw.Send(ctx, reminderReq(ChannelEmail, "k1"))
	r.gw.Send(ctx, reminderReq(ChannelSMS, "k2"))
	for _, e := range r.events(t) {
		joined := strings.Join([]string{e.ActorUserID, e.Action, e.ObjectType, e.ObjectID, e.Outcome, e.Source}, " ")
		for _, secret := range []string{synthEmail, synthPhone, "SYNTH Clinic", "SYNTH Clinician", "Tue 24 Nov", synthClient} {
			if strings.Contains(joined, secret) {
				t.Fatalf("audit event carries PHI")
			}
		}
	}
}
