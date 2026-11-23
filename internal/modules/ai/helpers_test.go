package ai

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

// Synthetic phiguard fields for these tests only.
const (
	fTitle = "ai_test.title" // P0
	fNote  = "ai_test.note"  // P1
	fDiag  = "ai_test.diag"  // P2
	fPsy   = "ai_test.psy"   // P3
)

func init() {
	phiguard.Register(fTitle, phiguard.P0)
	phiguard.Register(fNote, phiguard.P1)
	phiguard.Register(fDiag, phiguard.P2)
	phiguard.Register(fPsy, phiguard.P3)
}

const (
	tenantA = "11111111-1111-4111-8111-111111111111"
	tenantB = "22222222-2222-4222-8222-222222222222"
	userA   = "33333333-3333-4333-8333-333333333333"
	userB   = "44444444-4444-4444-8444-444444444444"
)

var t0 = time.Date(2027, 3, 1, 15, 0, 0, 0, time.UTC)

// pol answers every tenant's policy; mfa is Full unless lowerMFA.
type pol struct {
	lowerMFA bool
	err      error
}

func (p pol) Policy(_ context.Context, id string) (authz.Policy, error) {
	if p.err != nil {
		return authz.Policy{}, p.err
	}
	sw := switches.Defaults()
	if p.lowerMFA {
		sw.MFA = switches.Lower
	}
	return authz.Policy{Tenant: switches.Tenant{ID: id, Switches: sw}}, nil
}

// aud keeps every event; fail makes every write fail.
type aud struct {
	mu     sync.Mutex
	events []audit.Event
	fail   bool
}

func (a *aud) Record(_ context.Context, e audit.Event) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fail {
		return errors.New("SYNTH audit down")
	}
	a.events = append(a.events, e)
	return nil
}

func (a *aud) actions() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, e := range a.events {
		out = append(out, e.Action+":"+e.Outcome)
	}
	return out
}

func (a *aud) last() audit.Event {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.events) == 0 {
		return audit.Event{}
	}
	return a.events[len(a.events)-1]
}

// set is a settings reader over a map; unset keys fall to the defaults.
type set map[string]string

func (s set) Get(_ context.Context, _, key string) (string, error) {
	v, ok := s[key]
	if !ok {
		return "", errors.New("unset")
	}
	return v, nil
}

// fakeBackend records each prompt and answers with reply.
type fakeBackend struct {
	mu      sync.Mutex
	ceiling phiguard.Class
	prompts []Prompt
	reply   func(p Prompt) (string, error)
	block   bool // wait for the deadline
}

func (f *fakeBackend) Name() string                 { return "fake" }
func (f *fakeBackend) Ceiling() phiguard.Class      { return f.ceiling }
func (f *fakeBackend) Model() (string, string)      { return "SYNTH-model", strings.Repeat("c", 64) }
func (f *fakeBackend) Health(context.Context) error { return nil }
func (f *fakeBackend) Complete(ctx context.Context, p Prompt) (Output, Usage, error) {
	f.mu.Lock()
	f.prompts = append(f.prompts, p)
	reply, block := f.reply, f.block
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		return Output{}, Usage{}, ctx.Err()
	}
	if reply == nil {
		return Output{Content: "SYNTH suggestion"}, Usage{TokensIn: 10, TokensOut: 2}, nil
	}
	s, err := reply(p)
	return Output{Content: s}, Usage{TokensIn: 10, TokensOut: 2}, err
}

func (f *fakeBackend) lastPrompt() Prompt {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.prompts) == 0 {
		return Prompt{}
	}
	return f.prompts[len(f.prompts)-1]
}

// records are the synthetic records Input reads, by subject id.
var records = map[string]string{
	"SYNTH-1": "SYNTH note one: client reports good week.",
	"SYNTH-2": "SYNTH note two: OTHER-SUBJECT-MARKER.",
}

func noteInput(_ context.Context, a authz.Actor, subjectID string) ([]Part, error) {
	if a.TenantID != tenantA {
		return nil, &phiguard.ClientError{Code: phiguard.ErrNotFound}
	}
	t, ok := records[subjectID]
	if !ok {
		return nil, &phiguard.ClientError{Code: phiguard.ErrNotFound}
	}
	return []Part{{Field: fNote, Label: "Note", Text: t}}, nil
}

func textAction() Action {
	return Action{ID: "synthmod.summary", Module: "synthmod", Title: "SYNTH summary", Roles: []authz.Role{authz.RoleClinician},
		Fields: []string{fNote, fTitle}, MaxClass: phiguard.P1, Instructions: "Summarise the note in one sentence.",
		Output: OutputText, MaxChars: 200, MaxInputChars: 5000, Input: noteInput}
}

func choiceAction() Action {
	a := textAction()
	a.ID, a.Title, a.Output, a.MaxChars, a.Choices = "synthmod.mood", "SYNTH mood", OutputChoice, 0, []string{"calm", "anxious", "unknown"}
	return a
}

func fieldsAction() Action {
	a := textAction()
	a.ID, a.Title, a.Output, a.MaxChars = "synthmod.plan", "SYNTH plan", OutputFields, 0
	a.OutFields = []Field{{Key: "goal", MaxChars: 50}, {Key: "step", MaxChars: 50}}
	return a
}

type harness struct {
	svc   *Service
	store *MemoryStore
	aud   *aud
	be    *fakeBackend
	now   *time.Time
	key   []byte
	set   set
}

func newHarness(t *testing.T, acts ...Action) *harness {
	t.Helper()
	reg := NewRegistry()
	if len(acts) == 0 {
		acts = []Action{textAction(), choiceAction(), fieldsAction()}
	}
	for _, a := range acts {
		if err := reg.Add(a); err != nil {
			t.Fatalf("Add %s: %v", a.ID, err)
		}
	}
	h := &harness{store: NewMemoryStore(), aud: &aud{}, be: &fakeBackend{ceiling: phiguard.P1}, set: set{}}
	now := t0
	h.now = &now
	h.key = make([]byte, 32)
	if _, err := rand.Read(h.key); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Deps{Registry: reg, Store: h.store, Policies: pol{}, Auditor: h.aud, Settings: h.set,
		FieldKey: h.key, Backend: h.be, Synthetic: true, Clock: func() time.Time { return *h.now }})
	if err != nil {
		t.Fatal(err)
	}
	h.svc = svc
	return h
}

var (
	clinician = authz.Actor{TenantID: tenantA, UserID: userA, Role: authz.RoleClinician, MFAVerified: true}
	other     = authz.Actor{TenantID: tenantA, UserID: userB, Role: authz.RoleClinician, MFAVerified: true}
)

func code(err error) phiguard.Code {
	if err == nil {
		return ""
	}
	return phiguard.ClientOf(err).Code
}

// ready requests a suggestion and runs it.
func (h *harness) ready(t *testing.T, a authz.Actor, actionID, subject string) Suggestion {
	t.Helper()
	s, err := h.svc.Request(context.Background(), a, actionID, subject)
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	if n := h.svc.Drain(context.Background()); n != 1 {
		t.Fatalf("drained %d", n)
	}
	got, err := h.svc.Get(context.Background(), a, s.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	return got
}
