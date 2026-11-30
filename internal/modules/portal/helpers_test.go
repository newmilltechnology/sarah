package portal_test

import (
	"context"
	"crypto/rand"
	"strings"
	"sync"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalfixtures"
	"newmill-platform/internal/settings"
)

// clock is a settable test clock.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// gate allows the ops in allow for every actor of a known role, and records
// what it was asked.
type gate struct {
	mu    sync.Mutex
	allow map[portal.StaffOp]bool
	asked []portal.StaffOp
}

func (g *gate) Allow(_ context.Context, a authz.Actor, op portal.StaffOp, _ string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asked = append(g.asked, op)
	return g.allow[op], nil
}

func allowAll() *gate {
	return &gate{allow: map[portal.StaffOp]bool{
		portal.OpMakeLink: true, portal.OpRevokeLink: true,
		portal.OpDecideBooking: true, portal.OpListBookings: true,
	}}
}

type env struct {
	t       *testing.T
	svc     *portal.Service
	store   *portal.MemoryStore
	chain   *audit.MemoryStore
	set     *settings.Settings
	clock   *clock
	gate    *gate
	tenant  string
	other   string
	client  string
	staff   authz.Actor
	birth   time.Time
	ref     string // a ref the synthetic purpose accepts in the clinic
	purpose portal.Purpose
}

func fieldKey(t *testing.T) []byte {
	t.Helper()
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		t.Fatal(err)
	}
	return k
}

func newSettings(t *testing.T) *settings.Settings {
	t.Helper()
	reg := settings.NewRegistry()
	if err := reg.Register(portal.Settings()...); err != nil {
		t.Fatalf("register portal settings: %v", err)
	}
	return &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
}

func setVal(t *testing.T, s *settings.Settings, tenant, key, v string) {
	t.Helper()
	if err := s.Set(context.Background(), tenant, key, v, portalfixtures.NewID(), time.Now()); err != nil {
		t.Fatalf("set %s: %v", key, err)
	}
}

// newEnv builds a Service over memory stores, with the portal on for the
// clinic and for the other clinic.
func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{
		t: t, clock: &clock{now: time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC)}, gate: allowAll(),
		tenant: portalfixtures.NewID(), other: portalfixtures.NewID(), client: portalfixtures.NewID(),
		birth: time.Date(1990, 4, 12, 0, 0, 0, 0, time.UTC),
	}
	e.staff = authz.Actor{TenantID: e.tenant, UserID: portalfixtures.NewID(), Role: authz.RoleFrontDesk, MFAVerified: true}
	store, err := portal.NewMemoryStore(fieldKey(t))
	if err != nil {
		t.Fatal(err)
	}
	e.store = store
	e.chain = audit.NewMemoryStore()
	e.set = newSettings(t)
	setVal(t, e.set, e.tenant, portal.SettingEnabled, "true")
	setVal(t, e.set, e.other, portal.SettingEnabled, "true")
	e.ref = portalfixtures.NewID()
	purposes := portal.NewPurposes()
	e.purpose = portalfixtures.SynthPurposeDef(func(ctx context.Context, a authz.Actor, subjectID, _ string) error {
		ok, err := e.gate.Allow(ctx, a, portal.OpMakeLink, subjectID)
		if err != nil {
			return err
		}
		if !ok {
			return portal.ErrForbidden
		}
		return nil
	}, func(_ context.Context, a authz.Actor, _, refID string) error {
		if a.TenantID != e.tenant || refID != e.ref {
			return portal.ErrBadRequest
		}
		return nil
	})
	if err := purposes.Register(e.purpose); err != nil {
		t.Fatal(err)
	}
	e.svc, err = portal.NewService(portal.Config{
		Store: store, BirthDates: portalfixtures.BirthDates{e.client: e.birth}, Gate: e.gate,
		Writer: audit.NewWriter(e.chain), Clock: e.clock.Now, Settings: e.set, Purposes: purposes,
	})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// link makes a link through the service.
func (e *env) link() (string, portal.Link) {
	e.t.Helper()
	tok, l, err := e.svc.MakeLinkFor(context.Background(), e.staff, e.purpose, e.client, e.ref, 0)
	if err != nil {
		e.t.Fatalf("MakeLink: %v", err)
	}
	return tok, l
}

// events returns the clinic's audit events.
func (e *env) events(tenant string) []audit.Event {
	e.t.Helper()
	ev, err := e.chain.All(context.Background(), tenant)
	if err != nil {
		e.t.Fatal(err)
	}
	return ev
}

// outcomes returns the outcomes of the clinic's events with action.
func (e *env) outcomes(tenant, action string) []string {
	var out []string
	for _, ev := range e.events(tenant) {
		if ev.Action == action {
			out = append(out, ev.Outcome)
		}
	}
	return out
}

// noSecretInChain fails if any audit field holds one of the secrets.
func (e *env) noSecretInChain(secrets ...string) {
	e.t.Helper()
	for _, tenant := range []string{e.tenant, e.other} {
		for _, ev := range e.events(tenant) {
			all := strings.Join([]string{ev.TenantID, ev.ActorUserID, ev.Action, ev.ObjectType, ev.ObjectID, ev.Outcome, ev.Source}, "|")
			for _, s := range secrets {
				if s != "" && strings.Contains(all, s) {
					e.t.Fatalf("an audit event carries a secret value (action %s)", ev.Action)
				}
			}
		}
	}
}

func emptySettings() *settings.Settings {
	return &settings.Settings{Registry: settings.NewRegistry(), Store: settings.NewMemoryStore()}
}

func noStoreSettings(t *testing.T) *settings.Settings {
	s := newSettings(t)
	s.Store = nil
	return s
}

func (e *env) writer() *audit.Writer { return audit.NewWriter(e.chain) }
