package messaging_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/messaging"
	"newmill-platform/internal/notify"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/uploads"
)

// Synthetic data only: every value here is made up and marked SYNTH.

func id(t *testing.T) string {
	t.Helper()
	v, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return v
}

type team map[string]bool // clinician|customer

func (tm team) OnCareTeam(tenantID, clinician, customer string) bool {
	return tm[clinician+"|"+customer]
}

type policies struct {
	tenant string
	set    switches.Set
	team   team
	fail   bool
}

func (p *policies) PolicyFor(ctx context.Context, tenantID, userID string) (authz.Policy, error) {
	if p.fail {
		return authz.Policy{}, errors.New("boom")
	}
	return authz.Policy{Tenant: switches.Tenant{ID: p.tenant, HIPAACovered: true, Switches: p.set}, CareTeam: p.team}, nil
}

type customers struct{ known map[string]bool }

func (c customers) Visible(ctx context.Context, a authz.Actor, customerID string) (bool, error) {
	return c.known[customerID], nil
}

type fixture struct {
	svc      *messaging.Service
	store    *messaging.MemoryStore
	chain    *audit.MemoryStore
	set      *settings.Settings
	tenant   string
	admin    authz.Actor
	desk     authz.Actor
	clin     authz.Actor
	other    authz.Actor
	tech     authz.Actor
	cust     string
	cust2    string
	key      []byte
	now      time.Time
	pol      *policies
	nowMu    sync.Mutex
	advanced time.Duration
}

func (f *fixture) clock() time.Time {
	f.nowMu.Lock()
	defer f.nowMu.Unlock()
	return f.now.Add(f.advanced)
}

func (f *fixture) advance(d time.Duration) {
	f.nowMu.Lock()
	f.advanced += d
	f.nowMu.Unlock()
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{tenant: id(t), cust: id(t), cust2: id(t), now: time.Date(2027, 3, 1, 15, 0, 0, 0, time.UTC)}
	actor := func(r authz.Role) authz.Actor {
		return authz.Actor{TenantID: f.tenant, UserID: id(t), Role: r, MFAVerified: true}
	}
	f.admin, f.desk, f.clin, f.other, f.tech = actor(authz.RoleAdmin), actor(authz.RoleFrontDesk), actor(authz.RoleClinician),
		actor(authz.RoleClinician), actor(authz.RoleMaintenanceTech)
	f.key = bytes.Repeat([]byte{7}, 32)
	f.store = messaging.NewMemoryStore()
	f.chain = audit.NewMemoryStore()
	reg := settings.NewRegistry()
	if err := reg.Register(messaging.Settings()...); err != nil {
		t.Fatal(err)
	}
	f.set = &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
	f.pol = &policies{tenant: f.tenant, team: team{f.clin.UserID + "|" + f.cust: true}}
	svc, err := messaging.New(messaging.Deps{Store: f.store, Policies: f.pol,
		Customers: customers{known: map[string]bool{f.cust: true, f.cust2: true}}, Writer: audit.NewWriter(f.chain),
		Settings: f.set, FieldKey: f.key, Class: phiguard.P1, Synthetic: true, Clock: f.clock})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	return f
}

func (f *fixture) start(t *testing.T, a authz.Actor, customer string) (messaging.Conversation, messaging.Message) {
	t.Helper()
	c, m, _, err := f.svc.Start(context.Background(), a, messaging.StartReq{CustomerID: customer,
		Subject: "SYNTH Your paperwork", Body: "SYNTH Hello, your forms are ready."})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return c, m
}

func (f *fixture) events(t *testing.T) []audit.Event {
	t.Helper()
	ev, err := f.chain.All(context.Background(), f.tenant)
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func TestNewRefusesIncompleteDeps(t *testing.T) {
	f := newFixture(t)
	good := messaging.Deps{Store: f.store, Policies: f.pol, Customers: customers{}, Writer: audit.NewWriter(f.chain), FieldKey: f.key, Class: phiguard.P1}
	if _, err := messaging.New(good); err != nil {
		t.Fatalf("good deps: %v", err)
	}
	for name, d := range map[string]messaging.Deps{
		"short key": {Store: f.store, Policies: f.pol, Customers: customers{}, Writer: audit.NewWriter(f.chain), FieldKey: f.key[:16], Class: phiguard.P1},
		"P3 class":  {Store: f.store, Policies: f.pol, Customers: customers{}, Writer: audit.NewWriter(f.chain), FieldKey: f.key, Class: phiguard.P3},
		"no store":  {Policies: f.pol, Customers: customers{}, Writer: audit.NewWriter(f.chain), FieldKey: f.key, Class: phiguard.P1},
		"no writer": {Store: f.store, Policies: f.pol, Customers: customers{}, FieldKey: f.key, Class: phiguard.P1},
	} {
		if _, err := messaging.New(d); err == nil {
			t.Errorf("%s: New accepted it", name)
		}
	}
}

func TestStartGetPostRoundTrip(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	c, m := f.start(t, f.desk, f.cust)
	if c.Subject != "SYNTH Your paperwork" || c.Status != messaging.StatusOpen || m.Seq != 1 || m.AuthorKind != messaging.KindStaff {
		t.Fatalf("start = %+v %+v", c, m)
	}
	m2, _, err := f.svc.Post(ctx, f.admin, c.ID, messaging.PostReq{Body: "SYNTH A second note.\r\nLine two."})
	if err != nil || m2.Seq != 2 || m2.Body != "SYNTH A second note.\nLine two." {
		t.Fatalf("Post = %+v, %v", m2, err)
	}
	got, msgs, err := f.svc.Get(ctx, f.desk, c.ID)
	if err != nil || len(msgs) != 2 || msgs[0].Body != "SYNTH Hello, your forms are ready." || got.LastSeq != 2 {
		t.Fatalf("Get = %+v %d, %v", got, len(msgs), err)
	}
}

func TestNothingIsStoredInClear(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	c, m, _, err := f.svc.Start(ctx, f.desk, messaging.StartReq{CustomerID: f.cust, Subject: "SYNTH-SECRET-SUBJECT",
		Body: "SYNTH-SECRET-BODY", Attachments: []messaging.NewAttachment{{Name: "SYNTH-SECRET-NAME.pdf",
			ContentType: "application/pdf", Size: 10, SHA256: strings.Repeat("a", 64)}}})
	if err != nil {
		t.Fatal(err)
	}
	row, _ := f.store.Get(ctx, f.tenant, c.ID)
	msgs, atts, _ := f.store.Messages(ctx, f.tenant, c.ID)
	all := append(append([]byte{}, row.SubjectEnc...), msgs[0].BodyEnc...)
	all = append(all, atts[0].NameEnc...)
	for _, s := range []string{"SECRET-SUBJECT", "SECRET-BODY", "SECRET-NAME"} {
		if bytes.Contains(all, []byte(s)) {
			t.Fatalf("%s stored in clear", s)
		}
	}
	// Each value is bound to its place: moving a body to another message
	// fails to open.
	if _, _, err := f.svc.Get(ctx, f.desk, c.ID); err != nil {
		t.Fatal(err)
	}
	for _, v := range []fmt.Stringer{c, m} {
		if strings.Contains(v.String(), "SECRET") || strings.Contains(fmt.Sprintf("%#v", v), "SECRET") {
			t.Fatal("a String form shows content")
		}
	}
	for _, e := range f.events(t) {
		if strings.Contains(fmt.Sprint(e), "SECRET") {
			t.Fatal("an audit row carries content")
		}
	}
}

func TestSealedValueBoundToItsPlace(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	c1, _ := f.start(t, f.desk, f.cust)
	c2, _ := f.start(t, f.desk, f.cust)
	// Swap the stored subjects: each must now fail to open.
	r1, _ := f.store.Get(ctx, f.tenant, c1.ID)
	r2, _ := f.store.Get(ctx, f.tenant, c2.ID)
	bad := messaging.NewMemoryStore()
	r1.SubjectEnc, r2.SubjectEnc = r2.SubjectEnc, r1.SubjectEnc
	m1, _, _ := f.store.Messages(ctx, f.tenant, c1.ID)
	if err := bad.Create(ctx, r1, m1[0], nil); err != nil {
		t.Fatal(err)
	}
	svc, _ := messaging.New(messaging.Deps{Store: bad, Policies: f.pol, Customers: customers{}, Writer: audit.NewWriter(f.chain),
		FieldKey: f.key, Class: phiguard.P1})
	if _, _, err := svc.Get(ctx, f.desk, c1.ID); !errors.Is(err, messaging.ErrInternal) {
		t.Fatalf("swapped subject opened: %v", err)
	}
}

func TestAccessRules(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	c, _ := f.start(t, f.desk, f.cust)
	// Clinician on the care team reads and writes; one off it does neither.
	if _, _, err := f.svc.Get(ctx, f.clin, c.ID); err != nil {
		t.Fatalf("care team clinician: %v", err)
	}
	if _, _, err := f.svc.Get(ctx, f.other, c.ID); !errors.Is(err, messaging.ErrNotFound) {
		t.Fatalf("other clinician read: %v", err)
	}
	if _, _, err := f.svc.Post(ctx, f.other, c.ID, messaging.PostReq{Body: "SYNTH x"}); !errors.Is(err, messaging.ErrNotFound) {
		t.Fatalf("other clinician post: %v", err)
	}
	// Property roles and disabled staff get nothing.
	if _, _, err := f.svc.Get(ctx, f.tech, c.ID); !errors.Is(err, messaging.ErrNotFound) {
		t.Fatalf("tech read: %v", err)
	}
	off := f.desk
	off.Disabled = true
	if _, _, err := f.svc.Get(ctx, off, c.ID); !errors.Is(err, messaging.ErrNotFound) {
		t.Fatalf("disabled read: %v", err)
	}
	// Another tenant's actor cannot see it.
	stranger := f.desk
	stranger.TenantID = id(t)
	if _, _, err := f.svc.Get(ctx, stranger, c.ID); !errors.Is(err, messaging.ErrNotFound) {
		t.Fatalf("cross tenant read: %v", err)
	}
	// MFA switch at Full refuses an actor without MFA.
	nomfa := f.desk
	nomfa.MFAVerified = false
	if _, _, err := f.svc.Get(ctx, nomfa, c.ID); !errors.Is(err, messaging.ErrNotFound) {
		t.Fatalf("no MFA read: %v", err)
	}
	// Start needs a visible customer.
	if _, _, _, err := f.svc.Start(ctx, f.desk, messaging.StartReq{CustomerID: id(t), Subject: "SYNTH s", Body: "SYNTH b"}); !errors.Is(err, messaging.ErrNotFound) {
		t.Fatalf("unknown customer: %v", err)
	}
	// A clinician off the team cannot start one either.
	if _, _, _, err := f.svc.Start(ctx, f.other, messaging.StartReq{CustomerID: f.cust, Subject: "SYNTH s", Body: "SYNTH b"}); !errors.Is(err, messaging.ErrNotFound) {
		t.Fatalf("off-team start: %v", err)
	}
	// Lists leave out what the actor may not read.
	f.start(t, f.desk, f.cust2)
	if l, err := f.svc.List(ctx, f.clin, messaging.Filter{}); err != nil || len(l) != 1 {
		t.Fatalf("clinician list = %d, %v", len(l), err)
	}
	if l, err := f.svc.List(ctx, f.desk, messaging.Filter{}); err != nil || len(l) != 2 {
		t.Fatalf("desk list = %d, %v", len(l), err)
	}
	// A policy failure is an internal error, not an allow.
	f.pol.fail = true
	if _, _, err := f.svc.Get(ctx, f.desk, c.ID); !errors.Is(err, messaging.ErrInternal) {
		t.Fatalf("policy failure: %v", err)
	}
	// Denials are audited.
	var denied int
	for _, e := range f.events(t) {
		if e.Outcome == messaging.OutcomeDenied {
			denied++
		}
	}
	if denied < 5 {
		t.Fatalf("denied audit rows = %d", denied)
	}
}

func TestValidation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	bad := []messaging.StartReq{
		{CustomerID: f.cust, Subject: "", Body: "SYNTH b"},
		{CustomerID: f.cust, Subject: "SYNTH s", Body: "   "},
		{CustomerID: f.cust, Subject: strings.Repeat("s", 201), Body: "SYNTH b"},
		{CustomerID: f.cust, Subject: "SYNTH\x00s", Body: "SYNTH b"},
		{CustomerID: f.cust, Subject: "SYNTH s", Body: strings.Repeat("b", messaging.DefaultMaxBodyChars+1)},
		{CustomerID: f.cust, Subject: "SYNTH s", Body: "SYNTH b", Attachments: []messaging.NewAttachment{{Name: "../x.pdf", ContentType: "application/pdf", Size: 1, SHA256: strings.Repeat("a", 64)}}},
		{CustomerID: f.cust, Subject: "SYNTH s", Body: "SYNTH b", Attachments: []messaging.NewAttachment{{Name: "x.mp4", ContentType: "video/mp4", Size: 1, SHA256: strings.Repeat("a", 64)}}},
		{CustomerID: f.cust, Subject: "SYNTH s", Body: "SYNTH b", Attachments: []messaging.NewAttachment{{Name: "x.pdf", ContentType: "application/pdf", Size: 26 << 20, SHA256: strings.Repeat("a", 64)}}},
		{CustomerID: f.cust, Subject: "SYNTH s", Body: "SYNTH b", Attachments: []messaging.NewAttachment{{Name: "x.pdf", ContentType: "application/pdf", Size: 1, SHA256: "nothex"}}},
	}
	for i, r := range bad {
		if _, _, _, err := f.svc.Start(ctx, f.desk, r); !errors.Is(err, messaging.ErrInvalid) {
			t.Errorf("case %d: %v", i, err)
		}
	}
	six := make([]messaging.NewAttachment, 6)
	for i := range six {
		six[i] = messaging.NewAttachment{Name: "x.pdf", ContentType: "application/pdf", Size: 1, SHA256: strings.Repeat("a", 64)}
	}
	if _, _, _, err := f.svc.Start(ctx, f.desk, messaging.StartReq{CustomerID: f.cust, Subject: "SYNTH s", Body: "SYNTH b", Attachments: six}); !errors.Is(err, messaging.ErrInvalid) {
		t.Fatalf("six attachments: %v", err)
	}
	// The setting narrows the body limit.
	if err := f.set.Set(ctx, f.tenant, messaging.SettingMaxBodyChars, "200", f.admin.UserID, f.now); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := f.svc.Start(ctx, f.desk, messaging.StartReq{CustomerID: f.cust, Subject: "SYNTH s", Body: strings.Repeat("b", 201)}); !errors.Is(err, messaging.ErrInvalid) {
		t.Fatalf("over the setting: %v", err)
	}
}

func TestReadMarksAndUnread(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	c, _ := f.start(t, f.desk, f.cust)
	if n, _ := f.svc.Unread(ctx, f.desk); n != 0 {
		t.Fatalf("own start unread = %d", n)
	}
	who := messaging.Customer{TenantID: f.tenant, CustomerID: f.cust}
	if l, _ := f.svc.CustomerList(ctx, who); len(l) != 1 || !l[0].HasUnread {
		t.Fatalf("customer sees no unread: %+v", l)
	}
	if _, _, err := f.svc.CustomerGet(ctx, who, c.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := f.svc.CustomerList(ctx, who); l[0].HasUnread {
		t.Fatal("still unread after the customer read it")
	}
	m, err := f.svc.CustomerReply(ctx, who, c.ID, "SYNTH Thank you.")
	if err != nil || m.Seq != 2 {
		t.Fatalf("reply = %+v, %v", m, err)
	}
	if n, _ := f.svc.Unread(ctx, f.desk); n != 1 {
		t.Fatalf("desk unread = %d", n)
	}
	if n, _ := f.svc.Unread(ctx, f.admin); n != 1 {
		t.Fatalf("admin unread = %d", n)
	}
	if err := f.svc.MarkRead(ctx, f.desk, c.ID, 2); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.MarkRead(ctx, f.desk, c.ID, 1); err != nil {
		t.Fatal(err)
	}
	if n, _ := f.svc.Unread(ctx, f.desk); n != 0 {
		t.Fatalf("desk unread after read = %d (a mark moved back?)", n)
	}
	if n, _ := f.svc.Unread(ctx, f.admin); n != 1 {
		t.Fatalf("marks are per staff member: admin unread = %d", n)
	}
	if err := f.svc.MarkRead(ctx, f.desk, c.ID, 3); !errors.Is(err, messaging.ErrInvalid) {
		t.Fatalf("mark past the end: %v", err)
	}
}

func TestCustomerSide(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	c, _ := f.start(t, f.desk, f.cust)
	other := messaging.Customer{TenantID: f.tenant, CustomerID: f.cust2}
	if _, _, err := f.svc.CustomerGet(ctx, other, c.ID); !errors.Is(err, messaging.ErrNotFound) {
		t.Fatalf("another customer read: %v", err)
	}
	if _, err := f.svc.CustomerReply(ctx, other, c.ID, "SYNTH x"); !errors.Is(err, messaging.ErrNotFound) {
		t.Fatalf("another customer reply: %v", err)
	}
	if l, _ := f.svc.CustomerList(ctx, other); len(l) != 0 {
		t.Fatal("another customer lists it")
	}
	who := messaging.Customer{TenantID: f.tenant, CustomerID: f.cust}
	if err := f.svc.SetOpen(ctx, f.desk, c.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CustomerReply(ctx, who, c.ID, "SYNTH x"); !errors.Is(err, messaging.ErrClosed) {
		t.Fatalf("reply to closed: %v", err)
	}
	// A staff message reopens it.
	if _, _, err := f.svc.Post(ctx, f.desk, c.ID, messaging.PostReq{Body: "SYNTH One more thing."}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CustomerReply(ctx, who, c.ID, "SYNTH ok"); err != nil {
		t.Fatalf("reply after reopen: %v", err)
	}
	// Customer start follows the setting.
	if _, _, err := f.svc.CustomerStart(ctx, who, "SYNTH Question", "SYNTH Can I move my visit?"); err != nil {
		t.Fatal(err)
	}
	if err := f.set.Set(ctx, f.tenant, messaging.SettingCustomerMayStart, "false", f.admin.UserID, f.now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.CustomerStart(ctx, who, "SYNTH Question", "SYNTH b"); !errors.Is(err, messaging.ErrForbidden) {
		t.Fatalf("start when off: %v", err)
	}
}

func TestAttachmentUploadChecks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	sha := strings.Repeat("b", 64)
	_, _, refs, err := f.svc.Start(ctx, f.desk, messaging.StartReq{CustomerID: f.cust, Subject: "SYNTH s", Body: "SYNTH b",
		Attachments: []messaging.NewAttachment{{Name: "SYNTH form.pdf", ContentType: "application/pdf", Size: 100, SHA256: sha}}})
	if err != nil || len(refs) != 1 || refs[0].Module != messaging.Name || refs[0].Kind != messaging.UploadKind {
		t.Fatalf("Start = %+v, %v", refs, err)
	}
	k := f.svc.UploadKindDef()
	ref := refs[0].Ref
	if err := k.MayUpload(ctx, f.desk, ref); err != nil {
		t.Fatalf("author may upload: %v", err)
	}
	if err := k.MayUpload(ctx, f.admin, ref); err == nil {
		t.Fatal("another staff member may upload to it")
	}
	if err := k.MayRead(ctx, f.other, ref); err == nil {
		t.Fatal("off-team clinician may read it")
	}
	file := uploads.File{ID: id(t), TenantID: f.tenant, Module: messaging.Name, Kind: messaging.UploadKind, Ref: ref,
		ContentType: "application/pdf", SHA256: sha, Size: 100, CreatedBy: f.desk.UserID}
	wrong := file
	wrong.SHA256 = strings.Repeat("c", 64)
	if err := k.Attached(ctx, f.desk, ref, wrong); err == nil {
		t.Fatal("a file that differs from the declaration was attached")
	}
	if err := k.Attached(ctx, f.desk, ref, file); err != nil {
		t.Fatalf("Attached: %v", err)
	}
	if err := k.MayUpload(ctx, f.desk, ref); err == nil {
		t.Fatal("a ready attachment takes another upload")
	}
	if err := k.MayRead(ctx, f.clin, ref); err != nil {
		t.Fatalf("care team clinician may read: %v", err)
	}
	if err := k.Attached(ctx, f.desk, ref, file); err == nil {
		t.Fatal("attached twice")
	}
}

func TestSettingsDeclareNoOnOff(t *testing.T) {
	for _, d := range messaging.Settings() {
		if strings.HasSuffix(d.Key, ".enabled") || strings.HasSuffix(d.Key, ".on") {
			t.Fatalf("on/off setting %s", d.Key)
		}
		if d.Module() != messaging.Name {
			t.Fatalf("setting %s outside the module", d.Key)
		}
	}
}

func TestTemplatesRegisterWithMinimumContent(t *testing.T) {
	reg := notify.NewRegistry()
	if err := reg.Register(messaging.Templates()...); err != nil {
		t.Fatalf("Register: %v", err)
	}
	for _, ch := range []notify.Channel{notify.ChannelEmail, notify.ChannelSMS} {
		for _, lvl := range []switches.Level{switches.Full, switches.Lower} {
			r, err := reg.Fill(messaging.TemplateID, ch, lvl, map[string]string{messaging.VarSenderName: "SYNTH Office"})
			if err != nil {
				t.Fatalf("Fill %s: %v", ch, err)
			}
			if !strings.Contains(r.Body, "SYNTH Office") || !strings.Contains(r.Body, "secure message") {
				t.Fatalf("body %q", r.Body)
			}
		}
	}
	for _, tpl := range messaging.Templates() {
		if len(tpl.Vars) != 1 || tpl.Vars[0].Class != phiguard.P0 {
			t.Fatal("the alert carries more than the sender name")
		}
		for _, x := range tpl.Texts {
			if x.Level != switches.Full {
				t.Fatal("the alert has a Lower text")
			}
		}
	}
}
