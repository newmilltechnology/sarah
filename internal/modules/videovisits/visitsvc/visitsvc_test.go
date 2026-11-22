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
	"newmill-platform/internal/modules/videovisits"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
)

// Synthetic ids only.
const (
	tenantA   = "11111111-1111-4111-8111-111111111111"
	tenantB   = "22222222-2222-4222-8222-222222222222"
	host      = "33333333-3333-4333-8333-333333333333"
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
	return ref == clientRef && (userID == host || userID == other)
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
	provider *videovisits.FakeProvider
	appts    appts
	mu       sync.Mutex
	now      time.Time
}

func (r *rig) set(t time.Time) { r.mu.Lock(); r.now = t; r.mu.Unlock() }

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{store: NewMemoryStore(), audits: audit.NewMemoryStore(), sets: settings.NewMemoryStore(), provider: videovisits.NewFakeProvider(), now: start}
	r.appts = appts{m: map[string]Appointment{tenantA + "/" + apptID: {
		ID: apptID, TenantID: tenantA, HostID: host, GuestRef: clientRef,
		Start: start, End: start.Add(50 * time.Minute), Bookable: true, Synthetic: true,
	}}}
	reg := settings.NewRegistry()
	if err := reg.Register(videovisits.Settings()...); err != nil {
		t.Fatal(err)
	}
	r.put(t, tenantA, videovisits.KeyEnabled, "true")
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
	if err := r.sets.Put(context.Background(), tenant, key, val, host, start); err != nil {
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
	o, err := r.svc.Open(context.Background(), actor(tenantA, host), apptID)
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
	r.set(start.Add(-videovisits.DefaultEarly))
	o := r.open(t)
	if len(o.HostSecret) != videovisits.TokenLen || len(o.GuestSecret) != videovisits.TokenLen || o.HostSecret == o.GuestSecret {
		t.Fatal("secrets are not two distinct links of the right length")
	}
	v := o.Visit
	if v.Status != videovisits.Scheduled || v.AppointmentID != apptID || v.HostID != host || !v.Synthetic || v.Provider != "fake" {
		t.Fatalf("visit %v", v)
	}
	if !r.provider.Open(tenantA, v.ProviderRoom) {
		t.Fatal("room not open")
	}
	for _, c := range []struct {
		secret string
		role   videovisits.Role
	}{{o.HostSecret, videovisits.HostRole}, {o.GuestSecret, videovisits.GuestRole}} {
		tok, ok, _ := r.store.TokenByHash(context.Background(), tenantA, videovisits.HashToken(c.secret))
		if !ok || tok.Role != c.role || tok.VisitID != v.ID || !tok.ExpiresAt.Equal(start.Add(50*time.Minute)) || tok.UsedAt != nil {
			t.Fatalf("token for %s wrong", c.role)
		}
	}
	if got := r.actions(t); len(got) != 1 || got[0] != videovisits.EventVisitOpened {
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
		{"bad id", nil, actor(tenantA, host), "nope", phiguard.ErrInvalid, ErrInvalid},
		{"upper-case id", nil, actor(tenantA, host), strings.ToUpper(apptID), phiguard.ErrInvalid, ErrInvalid},
		{"missing", nil, actor(tenantA, host), missingID, phiguard.ErrNotFound, nil},
		{"other tenant", nil, actor(tenantB, host), apptID, phiguard.ErrNotFound, nil},
		{"off care team", nil, actor(tenantA, offTeam), apptID, phiguard.ErrNotFound, nil},
		{"not its host", nil, actor(tenantA, other), apptID, phiguard.ErrForbidden, ErrForbidden},
		{"switched off", func(t *testing.T, r *rig) { r.put(t, tenantA, videovisits.KeyEnabled, "false") }, actor(tenantA, host), apptID, phiguard.ErrForbidden, ErrForbidden},
		{"too early", func(t *testing.T, r *rig) { r.set(start.Add(-videovisits.DefaultEarly - time.Nanosecond*1000)) }, actor(tenantA, host), apptID, phiguard.ErrInvalid, ErrNotOpenYet},
		{"at the end", func(t *testing.T, r *rig) { r.set(start.Add(50 * time.Minute)) }, actor(tenantA, host), apptID, phiguard.ErrInvalid, ErrNotOpenYet},
		{"early setting 0", func(t *testing.T, r *rig) {
			r.put(t, tenantA, videovisits.KeyOpenEarly, "0")
			r.set(start.Add(-time.Minute))
		}, actor(tenantA, host), apptID, phiguard.ErrInvalid, ErrNotOpenYet},
		{"not bookable", func(t *testing.T, r *rig) {
			a := r.appts.m[tenantA+"/"+apptID]
			a.Bookable = false
			r.appts.m[tenantA+"/"+apptID] = a
		}, actor(tenantA, host), apptID, phiguard.ErrInvalid, ErrInvalid},
		{"not synthetic", func(t *testing.T, r *rig) {
			a := r.appts.m[tenantA+"/"+apptID]
			a.Synthetic = false
			r.appts.m[tenantA+"/"+apptID] = a
		}, actor(tenantA, host), apptID, phiguard.ErrInvalid, ErrInvalid},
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
	if _, err := r.svc.Open(context.Background(), actor(tenantA, host), apptID); err != ErrConflict {
		t.Fatalf("got %v", err)
	}
	// Once the first visit is over, a new one may be opened.
	if _, err := r.svc.End(context.Background(), actor(tenantA, host), o.Visit.ID); err != nil {
		t.Fatal(err)
	}
	r.open(t)
}

func TestWaitingRoomFlow(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	o := r.open(t)
	j, err := r.svc.Join(ctx, tenantA, o.HostSecret)
	if err != nil || j.Role != videovisits.HostRole || j.Visit.Status != videovisits.Scheduled {
		t.Fatalf("host join: %v %v", err, j.Visit)
	}
	if _, err := r.svc.Admit(ctx, actor(tenantA, host), o.Visit.ID); err != ErrInvalid {
		t.Fatal("admit before the guest waits should be refused")
	}
	j, err = r.svc.Join(ctx, tenantA, o.GuestSecret)
	if err != nil || j.Role != videovisits.GuestRole || j.Visit.Status != videovisits.Waiting {
		t.Fatalf("guest join: %v %v", err, j.Visit)
	}
	if _, err := r.svc.Admit(ctx, actor(tenantA, other), o.Visit.ID); err != ErrForbidden {
		t.Fatal("another host admitted")
	}
	v, err := r.svc.Admit(ctx, actor(tenantA, host), o.Visit.ID)
	if err != nil || v.Status != videovisits.InProgress || v.OpenedAt == nil {
		t.Fatalf("admit: %v %v", err, v)
	}
	r.set(start.Add(30 * time.Minute))
	v, err = r.svc.End(ctx, actor(tenantA, host), o.Visit.ID)
	if err != nil || v.Status != videovisits.Ended || v.EndedAt == nil || !v.EndedAt.Equal(start.Add(30*time.Minute)) {
		t.Fatalf("end: %v %v", err, v)
	}
	if r.provider.Open(tenantA, v.ProviderRoom) {
		t.Fatal("room still open")
	}
	if _, err := r.svc.End(ctx, actor(tenantA, host), o.Visit.ID); err != ErrInvalid {
		t.Fatal("second end should be refused")
	}
	want := []string{videovisits.EventVisitOpened, videovisits.EventVisitJoined, videovisits.EventVisitGuestWaiting, authz.AuditDeny, videovisits.EventVisitStarted, videovisits.EventVisitEnded}
	if got := r.actions(t); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("audit %v, want %v", got, want)
	}
}

func TestNoWaitingRoomStartsAtOnce(t *testing.T) {
	r := newRig(t)
	r.put(t, tenantA, videovisits.KeyWaitingRoom, "false")
	o := r.open(t)
	j, err := r.svc.Join(context.Background(), tenantA, o.GuestSecret)
	if err != nil || j.Visit.Status != videovisits.InProgress || j.Visit.OpenedAt == nil {
		t.Fatalf("got %v %v", err, j.Visit)
	}
}

func TestEndBeforeStartCancels(t *testing.T) {
	r := newRig(t)
	o := r.open(t)
	v, err := r.svc.End(context.Background(), actor(tenantA, host), o.Visit.ID)
	if err != nil || v.Status != videovisits.Cancelled || v.EndedAt != nil {
		t.Fatalf("got %v %v", err, v)
	}
	if _, err := r.svc.Join(context.Background(), tenantA, o.GuestSecret); err != ErrLinkRefused {
		t.Fatal("a link to a cancelled visit worked")
	}
}

func TestJoinRefusals(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	o := r.open(t)
	wrong := strings.Repeat("A", videovisits.TokenLen)
	for name, f := range map[string]func() error{
		"wrong secret": func() error { _, err := r.svc.Join(ctx, tenantA, wrong); return err },
		"empty":        func() error { _, err := r.svc.Join(ctx, tenantA, ""); return err },
		"other tenant": func() error { _, err := r.svc.Join(ctx, tenantB, o.GuestSecret); return err },
		"bad tenant":   func() error { _, err := r.svc.Join(ctx, "x", o.GuestSecret); return err },
	} {
		if err := f(); err != ErrLinkRefused {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if _, err := r.svc.Join(ctx, tenantA, o.GuestSecret); err != nil {
		t.Fatalf("first use refused: %v", err)
	}
	if _, err := r.svc.Join(ctx, tenantA, o.GuestSecret); err != ErrLinkRefused {
		t.Fatal("a link worked twice")
	}
	r.set(start.Add(50 * time.Minute))
	if _, err := r.svc.Join(ctx, tenantA, o.HostSecret); err != ErrLinkRefused {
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
			if _, err := r.svc.Join(context.Background(), tenantA, o.GuestSecret); err == nil {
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
	_, _ = r.svc.Join(context.Background(), tenantA, o.GuestSecret)
	_, _ = r.svc.Join(context.Background(), tenantA, o.GuestSecret)
	for _, s := range []string{fmt.Sprint(o), fmt.Sprintf("%+v", o), fmt.Sprintf("%#v", o), o.String()} {
		if strings.Contains(s, o.GuestSecret) || strings.Contains(s, o.HostSecret) || strings.Contains(s, o.Visit.ProviderRoom) {
			t.Fatal("Opened prints a secret or the room")
		}
	}
	evs, _ := r.audits.All(context.Background(), tenantA)
	for _, e := range evs {
		all := fmt.Sprintf("%+v", e)
		if strings.Contains(all, o.GuestSecret) || strings.Contains(all, o.HostSecret) || strings.Contains(all, clientRef) || strings.Contains(all, o.Visit.ProviderRoom) {
			t.Fatal("an audit event holds a secret, the room or the guest")
		}
	}
	if ok, bad := audit.Verify(evs); !ok {
		t.Fatalf("audit chain breaks at %d", bad)
	}
}

func TestMemoryStoreRefusesNonSynthetic(t *testing.T) {
	m := NewMemoryStore()
	if err := m.CreateVisit(context.Background(), videovisits.Visit{ID: apptID, TenantID: tenantA}, nil); !errors.Is(err, ErrNotSynthetic) {
		t.Fatalf("got %v", err)
	}
}

func TestLiveVisitFor(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	if _, err := r.svc.LiveVisitFor(ctx, actor(tenantA, host), apptID); code(err) != phiguard.ErrNotFound {
		t.Fatalf("no visit yet: %v", err)
	}
	o := r.open(t)
	v, err := r.svc.LiveVisitFor(ctx, actor(tenantA, host), apptID)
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
		{"not its host", actor(tenantA, other), apptID, phiguard.ErrNotFound},
		{"off care team", actor(tenantA, offTeam), apptID, phiguard.ErrNotFound},
		{"other tenant", actor(tenantB, host), apptID, phiguard.ErrNotFound},
		{"missing", actor(tenantA, host), missingID, phiguard.ErrNotFound},
		{"bad id", actor(tenantA, host), "nope", phiguard.ErrInvalid},
	} {
		if _, err := r.svc.LiveVisitFor(ctx, c.a, c.id); code(err) != c.want {
			t.Fatalf("%s: code %q, want %q", c.name, code(err), c.want)
		}
	}
	if len(r.actions(t)) == before {
		t.Fatal("refused lookups left no audit trail")
	}
	if _, err := r.svc.End(ctx, actor(tenantA, host), o.Visit.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.LiveVisitFor(ctx, actor(tenantA, host), apptID); code(err) != phiguard.ErrNotFound {
		t.Fatalf("after the end: %v", err)
	}
}
