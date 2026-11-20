package visitsvc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/guard"
	"newmill-platform/internal/modules/telehealth"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
)

// Synthetic ids only.
const (
	tenantA   = "11111111-1111-4111-8111-111111111111"
	tenantB   = "22222222-2222-4222-8222-222222222222"
	clinician = "33333333-3333-4333-8333-333333333333"
	other     = "44444444-4444-4444-8444-444444444444"
	offTeam   = "55555555-5555-4555-8555-555555555555"
	clientRef = "66666666-6666-4666-8666-666666666666"
	apptID    = "7777aaaa-7777-4777-8777-77777777abcd"
	missingID = "88888888-8888-4888-8888-888888888888"
)

var start = time.Date(2026, 11, 20, 18, 0, 0, 0, time.UTC)

type policies struct{}

func (policies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}, CareTeam: team{}}, nil
}

type team struct{}

func (team) OnCareTeam(tenantID, userID, ref string) bool {
	return ref == clientRef && (userID == clinician || userID == other)
}

type appts struct{ m map[string]Appointment }

func (a appts) Appointment(ctx context.Context, tenantID, id string) (Appointment, bool, error) {
	ap, ok := a.m[tenantID+"/"+id]
	return ap, ok, nil
}

type rig struct {
	svc      *Service
	store    *MemoryStore
	audits   *audit.MemoryStore
	sets     *settings.MemoryStore
	provider *telehealth.FakeProvider
	appts    appts
	mu       sync.Mutex
	now      time.Time
}

func (r *rig) set(t time.Time) { r.mu.Lock(); r.now = t; r.mu.Unlock() }

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{store: NewMemoryStore(), audits: audit.NewMemoryStore(), sets: settings.NewMemoryStore(), provider: telehealth.NewFakeProvider(), now: start}
	r.appts = appts{m: map[string]Appointment{tenantA + "/" + apptID: {
		ID: apptID, TenantID: tenantA, ClinicianID: clinician, ClientRef: clientRef,
		Start: start, End: start.Add(50 * time.Minute), Bookable: true, Synthetic: true,
	}}}
	reg := settings.NewRegistry()
	if err := reg.Register(telehealth.Settings()...); err != nil {
		t.Fatal(err)
	}
	r.put(t, tenantA, telehealth.KeyEnabled, "true")
	w := audit.NewWriter(r.audits)
	g, err := guard.New(policies{}, w, "test")
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.now }
	r.svc, err = New(r.store, r.appts, g, w, &settings.Settings{Registry: reg, Store: r.sets}, r.provider, clock)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) put(t *testing.T, tenant, key, val string) {
	t.Helper()
	if err := r.sets.Put(context.Background(), tenant, key, val, clinician, start); err != nil {
		t.Fatal(err)
	}
}

func actor(tenant, user string) authz.Actor {
	return authz.Actor{TenantID: tenant, UserID: user, Role: authz.RoleClinician, MFAVerified: true}
}

func code(err error) phiguard.Code {
	if c := phiguard.ClientOf(err); c != nil {
		return c.Code
	}
	return ""
}

func (r *rig) open(t *testing.T) Opened {
	t.Helper()
	o, err := r.svc.Open(context.Background(), actor(tenantA, clinician), apptID)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return o
}

func (r *rig) actions(t *testing.T) []string {
	t.Helper()
	evs, err := r.audits.All(context.Background(), tenantA)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range evs {
		if e.Source == auditSource {
			out = append(out, e.Action)
		}
	}
	return out
}

func TestNewRefusesNil(t *testing.T) {
	if _, err := New(nil, nil, nil, nil, nil, nil, nil); !errors.Is(err, ErrMissingDependency) {
		t.Fatalf("got %v", err)
	}
}

func TestOpen(t *testing.T) {
	r := newRig(t)
	r.set(start.Add(-telehealth.DefaultEarly))
	o := r.open(t)
	if len(o.ClinicianSecret) != telehealth.TokenLen || len(o.ClientSecret) != telehealth.TokenLen || o.ClinicianSecret == o.ClientSecret {
		t.Fatal("secrets are not two distinct links of the right length")
	}
	v := o.Visit
	if v.Status != telehealth.Scheduled || v.AppointmentID != apptID || v.ClinicianID != clinician || !v.Synthetic || v.Provider != "fake" {
		t.Fatalf("visit %v", v)
	}
	if !r.provider.Open(tenantA, v.ProviderRoom) {
		t.Fatal("room not open")
	}
	for _, c := range []struct {
		secret string
		role   telehealth.Role
	}{{o.ClinicianSecret, telehealth.ClinicianRole}, {o.ClientSecret, telehealth.ClientRole}} {
		tok, ok, _ := r.store.TokenByHash(context.Background(), tenantA, telehealth.HashToken(c.secret))
		if !ok || tok.Role != c.role || tok.VisitID != v.ID || !tok.ExpiresAt.Equal(start.Add(50*time.Minute)) || tok.UsedAt != nil {
			t.Fatalf("token for %s wrong", c.role)
		}
	}
	if got := r.actions(t); len(got) != 1 || got[0] != telehealth.EventVisitOpened {
		t.Fatalf("audit %v", got)
	}
}

func TestOpenRefusals(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		setup func(t *testing.T, r *rig)
		a     authz.Actor
		id    string
		want  phiguard.Code
		exact error
	}{
		{"bad id", nil, actor(tenantA, clinician), "nope", phiguard.ErrInvalid, ErrInvalid},
		{"upper-case id", nil, actor(tenantA, clinician), strings.ToUpper(apptID), phiguard.ErrInvalid, ErrInvalid},
		{"missing", nil, actor(tenantA, clinician), missingID, phiguard.ErrNotFound, nil},
		{"other tenant", nil, actor(tenantB, clinician), apptID, phiguard.ErrNotFound, nil},
		{"off care team", nil, actor(tenantA, offTeam), apptID, phiguard.ErrNotFound, nil},
		{"not its clinician", nil, actor(tenantA, other), apptID, phiguard.ErrForbidden, ErrForbidden},
		{"switched off", func(t *testing.T, r *rig) { r.put(t, tenantA, telehealth.KeyEnabled, "false") }, actor(tenantA, clinician), apptID, phiguard.ErrForbidden, ErrForbidden},
		{"too early", func(t *testing.T, r *rig) { r.set(start.Add(-telehealth.DefaultEarly - time.Nanosecond*1000)) }, actor(tenantA, clinician), apptID, phiguard.ErrInvalid, ErrNotOpenYet},
		{"at the end", func(t *testing.T, r *rig) { r.set(start.Add(50 * time.Minute)) }, actor(tenantA, clinician), apptID, phiguard.ErrInvalid, ErrNotOpenYet},
		{"early setting 0", func(t *testing.T, r *rig) {
			r.put(t, tenantA, telehealth.KeyOpenEarly, "0")
			r.set(start.Add(-time.Minute))
		}, actor(tenantA, clinician), apptID, phiguard.ErrInvalid, ErrNotOpenYet},
		{"not bookable", func(t *testing.T, r *rig) {
			a := r.appts.m[tenantA+"/"+apptID]
			a.Bookable = false
			r.appts.m[tenantA+"/"+apptID] = a
		}, actor(tenantA, clinician), apptID, phiguard.ErrInvalid, ErrInvalid},
		{"not synthetic", func(t *testing.T, r *rig) {
			a := r.appts.m[tenantA+"/"+apptID]
			a.Synthetic = false
			r.appts.m[tenantA+"/"+apptID] = a
		}, actor(tenantA, clinician), apptID, phiguard.ErrInvalid, ErrInvalid},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			if c.setup != nil {
				c.setup(t, r)
			}
			_, err := r.svc.Open(ctx, c.a, c.id)
			if code(err) != c.want {
				t.Fatalf("code %q, want %q", code(err), c.want)
			}
			if c.exact != nil && err != c.exact {
				t.Fatalf("got a different error value")
			}
			if _, live, _ := r.store.LiveVisit(ctx, tenantA, apptID); live {
				t.Fatal("a visit was stored")
			}
		})
	}
}

func TestOpenTwiceConflicts(t *testing.T) {
	r := newRig(t)
	o := r.open(t)
	if _, err := r.svc.Open(context.Background(), actor(tenantA, clinician), apptID); err != ErrConflict {
		t.Fatalf("got %v", err)
	}
	// Once the first visit is over, a new one may be opened.
	if _, err := r.svc.End(context.Background(), actor(tenantA, clinician), o.Visit.ID); err != nil {
		t.Fatal(err)
	}
	r.open(t)
}

func TestWaitingRoomFlow(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	o := r.open(t)
	j, err := r.svc.Join(ctx, tenantA, o.ClinicianSecret)
	if err != nil || j.Role != telehealth.ClinicianRole || j.Visit.Status != telehealth.Scheduled {
		t.Fatalf("clinician join: %v %v", err, j.Visit)
	}
	if _, err := r.svc.Admit(ctx, actor(tenantA, clinician), o.Visit.ID); err != ErrInvalid {
		t.Fatal("admit before the client waits should be refused")
	}
	j, err = r.svc.Join(ctx, tenantA, o.ClientSecret)
	if err != nil || j.Role != telehealth.ClientRole || j.Visit.Status != telehealth.Waiting {
		t.Fatalf("client join: %v %v", err, j.Visit)
	}
	if _, err := r.svc.Admit(ctx, actor(tenantA, other), o.Visit.ID); err != ErrForbidden {
		t.Fatal("another clinician admitted")
	}
	v, err := r.svc.Admit(ctx, actor(tenantA, clinician), o.Visit.ID)
	if err != nil || v.Status != telehealth.InProgress || v.OpenedAt == nil {
		t.Fatalf("admit: %v %v", err, v)
	}
	r.set(start.Add(30 * time.Minute))
	v, err = r.svc.End(ctx, actor(tenantA, clinician), o.Visit.ID)
	if err != nil || v.Status != telehealth.Ended || v.EndedAt == nil || !v.EndedAt.Equal(start.Add(30*time.Minute)) {
		t.Fatalf("end: %v %v", err, v)
	}
	if r.provider.Open(tenantA, v.ProviderRoom) {
		t.Fatal("room still open")
	}
	if _, err := r.svc.End(ctx, actor(tenantA, clinician), o.Visit.ID); err != ErrInvalid {
		t.Fatal("second end should be refused")
	}
	want := []string{telehealth.EventVisitOpened, telehealth.EventVisitJoined, telehealth.EventVisitClientWaiting, authz.AuditDeny, telehealth.EventVisitStarted, telehealth.EventVisitEnded}
	if got := r.actions(t); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("audit %v, want %v", got, want)
	}
}

func TestNoWaitingRoomStartsAtOnce(t *testing.T) {
	r := newRig(t)
	r.put(t, tenantA, telehealth.KeyWaitingRoom, "false")
	o := r.open(t)
	j, err := r.svc.Join(context.Background(), tenantA, o.ClientSecret)
	if err != nil || j.Visit.Status != telehealth.InProgress || j.Visit.OpenedAt == nil {
		t.Fatalf("got %v %v", err, j.Visit)
	}
}

func TestEndBeforeStartCancels(t *testing.T) {
	r := newRig(t)
	o := r.open(t)
	v, err := r.svc.End(context.Background(), actor(tenantA, clinician), o.Visit.ID)
	if err != nil || v.Status != telehealth.Cancelled || v.EndedAt != nil {
		t.Fatalf("got %v %v", err, v)
	}
	if _, err := r.svc.Join(context.Background(), tenantA, o.ClientSecret); err != ErrLinkRefused {
		t.Fatal("a link to a cancelled visit worked")
	}
}

func TestJoinRefusals(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	o := r.open(t)
	wrong := strings.Repeat("A", telehealth.TokenLen)
	for name, f := range map[string]func() error{
		"wrong secret": func() error { _, err := r.svc.Join(ctx, tenantA, wrong); return err },
		"empty":        func() error { _, err := r.svc.Join(ctx, tenantA, ""); return err },
		"other tenant": func() error { _, err := r.svc.Join(ctx, tenantB, o.ClientSecret); return err },
		"bad tenant":   func() error { _, err := r.svc.Join(ctx, "x", o.ClientSecret); return err },
	} {
		if err := f(); err != ErrLinkRefused {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if _, err := r.svc.Join(ctx, tenantA, o.ClientSecret); err != nil {
		t.Fatalf("first use refused: %v", err)
	}
	if _, err := r.svc.Join(ctx, tenantA, o.ClientSecret); err != ErrLinkRefused {
		t.Fatal("a link worked twice")
	}
	r.set(start.Add(50 * time.Minute))
	if _, err := r.svc.Join(ctx, tenantA, o.ClinicianSecret); err != ErrLinkRefused {
		t.Fatal("an expired link worked")
	}
}

func TestJoinRaceOneWinner(t *testing.T) {
	r := newRig(t)
	o := r.open(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := r.svc.Join(context.Background(), tenantA, o.ClientSecret); err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d joins won", wins)
	}
}

func TestNothingSecretLeaks(t *testing.T) {
	r := newRig(t)
	o := r.open(t)
	_, _ = r.svc.Join(context.Background(), tenantA, o.ClientSecret)
	_, _ = r.svc.Join(context.Background(), tenantA, o.ClientSecret)
	for _, s := range []string{fmt.Sprint(o), fmt.Sprintf("%+v", o), fmt.Sprintf("%#v", o), o.String()} {
		if strings.Contains(s, o.ClientSecret) || strings.Contains(s, o.ClinicianSecret) || strings.Contains(s, o.Visit.ProviderRoom) {
			t.Fatal("Opened prints a secret or the room")
		}
	}
	evs, _ := r.audits.All(context.Background(), tenantA)
	for _, e := range evs {
		all := fmt.Sprintf("%+v", e)
		if strings.Contains(all, o.ClientSecret) || strings.Contains(all, o.ClinicianSecret) || strings.Contains(all, clientRef) || strings.Contains(all, o.Visit.ProviderRoom) {
			t.Fatal("an audit event holds a secret, the room or the client")
		}
	}
	if ok, bad := audit.Verify(evs); !ok {
		t.Fatalf("audit chain breaks at %d", bad)
	}
}

func TestMemoryStoreRefusesNonSynthetic(t *testing.T) {
	m := NewMemoryStore()
	if err := m.CreateVisit(context.Background(), telehealth.Visit{ID: apptID, TenantID: tenantA}, nil); !errors.Is(err, ErrNotSynthetic) {
		t.Fatalf("got %v", err)
	}
}

func TestLiveVisitFor(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	if _, err := r.svc.LiveVisitFor(ctx, actor(tenantA, clinician), apptID); code(err) != phiguard.ErrNotFound {
		t.Fatalf("no visit yet: %v", err)
	}
	o := r.open(t)
	v, err := r.svc.LiveVisitFor(ctx, actor(tenantA, clinician), apptID)
	if err != nil || v.ID != o.Visit.ID {
		t.Fatalf("got %+v, %v", v, err)
	}
	before := len(r.actions(t))
	for _, c := range []struct {
		name string
		a    authz.Actor
		id   string
		want phiguard.Code
	}{
		{"not its clinician", actor(tenantA, other), apptID, phiguard.ErrNotFound},
		{"off care team", actor(tenantA, offTeam), apptID, phiguard.ErrNotFound},
		{"other tenant", actor(tenantB, clinician), apptID, phiguard.ErrNotFound},
		{"missing", actor(tenantA, clinician), missingID, phiguard.ErrNotFound},
		{"bad id", actor(tenantA, clinician), "nope", phiguard.ErrInvalid},
	} {
		if _, err := r.svc.LiveVisitFor(ctx, c.a, c.id); code(err) != c.want {
			t.Fatalf("%s: code %q, want %q", c.name, code(err), c.want)
		}
	}
	if len(r.actions(t)) == before {
		t.Fatal("refused lookups left no audit trail")
	}
	if _, err := r.svc.End(ctx, actor(tenantA, clinician), o.Visit.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.LiveVisitFor(ctx, actor(tenantA, clinician), apptID); code(err) != phiguard.ErrNotFound {
		t.Fatalf("after the end: %v", err)
	}
}
