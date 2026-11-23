package ai

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

// countingPol counts its calls and can answer for another tenant.
type countingPol struct {
	calls    int
	tenant   string
	lowerMFA bool
}

func (p *countingPol) Policy(_ context.Context, id string) (authz.Policy, error) {
	p.calls++
	if p.tenant != "" {
		id = p.tenant
	}
	sw := switches.Defaults()
	if p.lowerMFA {
		sw.MFA = switches.Lower
	}
	return authz.Policy{Tenant: switches.Tenant{ID: id, Switches: sw}}, nil
}

// The gate runs in reporting's order: ids, then disabled and role, then
// the tenant's policy, then MFA; the action's roles come after, as
// not_found. Each refusal is audited as ai.refused.
func TestGateOrder(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	p := &countingPol{}
	h.svc.d.Policies = p
	cases := []struct {
		name     string
		a        authz.Actor
		want     phiguard.Code
		polCalls int
		outcome  string
	}{
		{"no user", authz.Actor{TenantID: tenantA, Role: authz.RoleClinician}, phiguard.ErrUnauthenticated, 0, "unauthenticated"},
		{"disabled, no mfa, wrong role", authz.Actor{TenantID: tenantA, UserID: userA, Role: authz.RoleFrontDesk, Disabled: true}, phiguard.ErrForbidden, 0, "forbidden"},
		{"unknown role", authz.Actor{TenantID: tenantA, UserID: userA, Role: "root", MFAVerified: true}, phiguard.ErrForbidden, 0, "forbidden"},
		{"no mfa, wrong role", authz.Actor{TenantID: tenantA, UserID: userA, Role: authz.RoleFrontDesk}, phiguard.ErrForbidden, 1, "forbidden"},
		{"wrong role", authz.Actor{TenantID: tenantA, UserID: userA, Role: authz.RoleFrontDesk, MFAVerified: true}, phiguard.ErrNotFound, 1, OutcomeDenied},
	}
	for _, c := range cases {
		p.calls = 0
		_, err := h.svc.Request(ctx, c.a, "synthmod.summary", "SYNTH-1")
		if code(err) != c.want || p.calls != c.polCalls {
			t.Errorf("%s: %v, %d policy calls", c.name, err, p.calls)
		}
		if e := h.aud.last(); e.Action != ActionRefused || e.Outcome != c.outcome || e.ObjectID != "synthmod.summary" {
			t.Errorf("%s: audit %+v", c.name, e)
		}
	}
	// The policy of another tenant.
	p.tenant = tenantB
	if _, err := h.svc.Request(ctx, clinician, "synthmod.summary", "SYNTH-1"); code(err) != phiguard.ErrForbidden {
		t.Errorf("cross tenant: %v", err)
	}
	// With the mfa switch lowered, an actor without MFA passes.
	p.tenant, p.lowerMFA = "", true
	noMFA := clinician
	noMFA.MFAVerified = false
	if _, err := h.svc.Request(ctx, noMFA, "synthmod.summary", "SYNTH-1"); err != nil {
		t.Errorf("lowered mfa: %v", err)
	}
	// No tenant: refused, nothing to audit to.
	n := len(h.aud.actions())
	if _, err := h.svc.Request(ctx, authz.Actor{UserID: userA, Role: authz.RoleClinician}, "synthmod.summary", "SYNTH-1"); code(err) != phiguard.ErrUnauthenticated {
		t.Errorf("no tenant: %v", err)
	}
	if len(h.aud.actions()) != n {
		t.Error("an event with no tenant was written")
	}
}

// Missing and not permitted both answer not_found; the audit tells them
// apart, and never writes an id the caller made up.
func TestNotFoundAuditedApart(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	if _, err := h.svc.Request(ctx, clinician, "synthmod.made_up", "SYNTH-1"); code(err) != phiguard.ErrNotFound {
		t.Fatalf("missing: %v", err)
	}
	if e := h.aud.last(); e.Outcome != OutcomeMissing || e.ObjectID != "" {
		t.Fatalf("missing audit %+v", e)
	}
	fd := clinician
	fd.Role = authz.RoleFrontDesk
	if _, err := h.svc.Request(ctx, fd, "synthmod.summary", "SYNTH-1"); code(err) != phiguard.ErrNotFound {
		t.Fatalf("not permitted: %v", err)
	}
	if e := h.aud.last(); e.Outcome != OutcomeDenied {
		t.Fatalf("denied audit %+v", e)
	}
	// A record the owner refuses to the actor is not_found too.
	if _, err := h.svc.Request(ctx, clinician, "synthmod.summary", "SYNTH-nobody"); code(err) != phiguard.ErrNotFound {
		t.Fatalf("owner refused: %v", err)
	}
	if _, err := h.svc.Request(ctx, clinician, "synthmod.summary", "bad id!"); code(err) != phiguard.ErrInvalid {
		t.Fatalf("bad subject: %v", err)
	}
}

// The limits are counted from the store's rows, not from memory: rows
// filed before the service existed count.
func TestLimitsCountedFromStore(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.set[SettingMaxPerUserPerHour] = "2"
	h.set[SettingMaxPerTenantPerHour] = "3"
	h.set[SettingMaxQueued] = "100"
	seed := func(actor string, at time.Time, status string) {
		id := fmt.Sprintf("aaaaaaaa-aaaa-4aaa-8aaa-%012d", len(h.store.reqs)+1)
		if err := h.store.Insert(ctx, RequestRow{ID: id, TenantID: tenantA, ActionID: "synthmod.summary", ActorID: actor,
			SubjectType: "synthmod", SubjectID: "SYNTH-1", Status: StatusQueued, InputSHA256: strings.Repeat("a", 64), CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
		if status != StatusQueued {
			_ = h.store.Start(ctx, tenantA, id, at)
			_ = h.store.Finish(ctx, tenantA, id, Finish{Status: StatusFailed, Code: "timeout", At: at})
		}
	}
	seed(userA, t0.Add(-2*time.Hour), StatusFailed) // outside the hour
	seed(userA, t0.Add(-30*time.Minute), StatusFailed)
	if _, err := h.svc.Request(ctx, clinician, "synthmod.summary", "SYNTH-1"); err != nil {
		t.Fatalf("first: %v", err)
	}
	if _, err := h.svc.Request(ctx, clinician, "synthmod.summary", "SYNTH-1"); code(err) != CodeLimit {
		t.Fatalf("per person: %v", err)
	}
	if _, err := h.svc.Request(ctx, other, "synthmod.summary", "SYNTH-1"); err != nil {
		t.Fatalf("other person: %v", err)
	}
	h.set[SettingMaxPerUserPerHour] = "100"
	if _, err := h.svc.Request(ctx, other, "synthmod.summary", "SYNTH-1"); code(err) != CodeLimit {
		t.Fatalf("per tenant: %v", err)
	}
	if e := h.aud.last(); e.Action != ActionRefused || e.Outcome != string(CodeLimit) {
		t.Fatalf("limit audit %+v", e)
	}
	// A new service over the same store sees the same count.
	again, err := New(h.svc.d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := again.Request(ctx, other, "synthmod.summary", "SYNTH-1"); code(err) != CodeLimit {
		t.Fatalf("restarted: %v", err)
	}
	// The queue: pending rows against ai.max_queued.
	h.set[SettingMaxPerTenantPerHour] = "100"
	h.set[SettingMaxQueued] = "2" // two of this test's requests wait
	if _, err := h.svc.Request(ctx, other, "synthmod.summary", "SYNTH-1"); code(err) != CodeBusy {
		t.Fatalf("queue: %v", err)
	}
	h.svc.Drain(ctx)
	if _, err := h.svc.Request(ctx, other, "synthmod.summary", "SYNTH-1"); err != nil {
		t.Fatalf("after drain: %v", err)
	}
}

// Class ceilings: a part whose field the action did not declare, or whose
// class is above the action's or the backend's, is refused as class.
func TestClassCeilings(t *testing.T) {
	ctx := context.Background()
	parts := []Part{{Field: fNote, Label: "Note", Text: "SYNTH"}}
	act := textAction()
	act.Input = func(context.Context, authz.Actor, string) ([]Part, error) { return parts, nil }
	h := newHarness(t, act)
	if _, err := h.svc.Request(ctx, clinician, act.ID, "SYNTH-1"); err != nil {
		t.Fatalf("P1 on a P1 backend: %v", err)
	}
	h.be.ceiling = phiguard.P0
	if _, err := h.svc.Request(ctx, clinician, act.ID, "SYNTH-1"); code(err) != CodeClass {
		t.Fatalf("P1 on a P0 backend: %v", err)
	}
	h.be.ceiling = phiguard.P3 // a backend claiming more is still held to P1
	for _, f := range []string{fDiag, fPsy, "ai_test.unregistered"} {
		parts = []Part{{Field: f, Label: "x", Text: "SYNTH"}}
		if _, err := h.svc.Request(ctx, clinician, act.ID, "SYNTH-1"); code(err) != CodeClass {
			t.Errorf("undeclared %s: %v", f, err)
		}
	}
	// A P0-only action whose Input returns a declared P1 field cannot be
	// registered; an action at P0 returning a P1 field it did not declare is
	// refused at request time.
	p0 := textAction()
	p0.ID, p0.MaxClass, p0.Fields = "synthmod.titles", phiguard.P0, []string{fTitle}
	p0.Input = func(context.Context, authz.Actor, string) ([]Part, error) {
		return []Part{{Field: fNote, Label: "Note", Text: "SYNTH"}}, nil
	}
	h2 := newHarness(t, p0)
	if _, err := h2.svc.Request(ctx, clinician, p0.ID, "SYNTH-1"); code(err) != CodeClass {
		t.Fatalf("P1 from a P0 action: %v", err)
	}
	if e := h2.aud.last(); e.Outcome != string(CodeClass) {
		t.Fatalf("class audit %+v", e)
	}
}

func TestInputSizeCaps(t *testing.T) {
	ctx := context.Background()
	text := strings.Repeat("é", 2000)
	act := textAction()
	act.MaxInputChars = 1000
	act.Input = func(context.Context, authz.Actor, string) ([]Part, error) {
		return []Part{{Field: fNote, Label: "N", Text: text}}, nil
	}
	h := newHarness(t, act)
	if _, err := h.svc.Request(ctx, clinician, act.ID, "SYNTH-1"); code(err) != CodeTooLarge {
		t.Fatalf("action cap: %v", err)
	}
	text = strings.Repeat("é", 900)
	if _, err := h.svc.Request(ctx, clinician, act.ID, "SYNTH-1"); err != nil {
		t.Fatalf("within cap: %v", err)
	}
	// The clinic's setting lowers it (its floor is 1000).
	act.MaxInputChars = 5000
	h = newHarness(t, act)
	h.set[SettingMaxInputChars] = "1000"
	text = strings.Repeat("x", 1200)
	if _, err := h.svc.Request(ctx, clinician, act.ID, "SYNTH-1"); code(err) != CodeTooLarge {
		t.Fatalf("setting cap: %v", err)
	}
}

func TestNoEndpointIsUnavailable(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.svc.d.Backend = nil
	avail, list, err := h.svc.Actions(ctx, clinician, "")
	if err != nil || avail || len(list) != 3 {
		t.Fatalf("Actions = %v %v %v", avail, list, err)
	}
	if _, err := h.svc.Request(ctx, clinician, "synthmod.summary", "SYNTH-1"); code(err) != CodeUnavailable {
		t.Fatalf("Request: %v", err)
	}
}

func TestActionsFilterByRoleAndModule(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	avail, list, err := h.svc.Actions(ctx, clinician, "synthmod")
	if err != nil || !avail || len(list) != 3 || list[0].ID != "synthmod.mood" {
		t.Fatalf("Actions = %v %+v %v", avail, list, err)
	}
	if _, list, _ := h.svc.Actions(ctx, clinician, "othermod"); len(list) != 0 {
		t.Fatalf("other module: %+v", list)
	}
	fd := clinician
	fd.Role = authz.RoleFrontDesk
	if _, list, _ := h.svc.Actions(ctx, fd, ""); len(list) != 0 {
		t.Fatalf("front desk: %+v", list)
	}
	if n := len(h.aud.actions()); n != 0 {
		t.Fatalf("listing wrote %d events", n)
	}
}

// The whole path: queued, ready, read, used; the audit trail in order.
func TestRequestToDecision(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	s, err := h.svc.Request(ctx, clinician, "synthmod.summary", "SYNTH-1")
	if err != nil || s.Status != StatusQueued || s.ActionID != "synthmod.summary" || s.SubjectID != "SYNTH-1" {
		t.Fatalf("Request = %+v, %v", s, err)
	}
	got, err := h.svc.Get(ctx, clinician, s.ID)
	if err != nil || got.Status != StatusQueued || got.Text != "" {
		t.Fatalf("queued Get = %+v, %v", got, err)
	}
	h.svc.Drain(ctx)
	got, err = h.svc.Get(ctx, clinician, s.ID)
	if err != nil || got.Status != StatusReady || got.Text != "SYNTH suggestion" || got.ExpiresAt == nil ||
		!got.ExpiresAt.Equal(t0.Add(60*time.Minute)) {
		t.Fatalf("ready Get = %+v, %v", got, err)
	}
	row, _ := h.store.Get(ctx, tenantA, s.ID)
	if row.Backend != "fake" || row.ModelID != "SYNTH-model" || row.ModelSHA256 != strings.Repeat("c", 64) ||
		len(row.InputSHA256) != 64 || len(row.OutputSHA256) != 64 || row.TokensIn != 10 || row.TokensOut != 2 || !row.Synthetic {
		t.Fatalf("row = %+v", row)
	}
	if err := h.svc.Decide(ctx, clinician, s.ID, "applied"); code(err) != phiguard.ErrInvalid {
		t.Fatalf("unknown decision: %v", err)
	}
	if err := h.svc.Decide(ctx, clinician, s.ID, DecisionUsed); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if err := h.svc.Decide(ctx, clinician, s.ID, DecisionDiscarded); code(err) != phiguard.ErrInvalid {
		t.Fatalf("Decide twice: %v", err)
	}
	got, _ = h.svc.Get(ctx, clinician, s.ID)
	if got.Status != StatusUsed || got.Text != "" {
		t.Fatalf("after decision = %+v", got)
	}
	want := []string{"ai.view:queued", "ai.complete:ready", "ai.view:ready", "ai.refused:invalid", "ai.used:allowed", "ai.refused:invalid", "ai.view:used"}
	got2 := h.aud.actions()
	if len(got2) < len(want)+1 || got2[0] != "ai.request:allowed" {
		t.Fatalf("audit %v", got2)
	}
	for i, w := range want {
		if got2[i+1] != w {
			t.Fatalf("audit %v, want %v after the request", got2, want)
		}
	}
}

// Only the requester can read or decide a suggestion; anyone else gets
// not_found, audited as denied.
func TestOnlyRequesterReads(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	s := h.ready(t, clinician, "synthmod.summary", "SYNTH-1")
	if _, err := h.svc.Get(ctx, other, s.ID); code(err) != phiguard.ErrNotFound {
		t.Fatalf("other reads: %v", err)
	}
	if e := h.aud.last(); e.Action != ActionRefused || e.Outcome != OutcomeDenied || e.ActorUserID != userB {
		t.Fatalf("audit %+v", e)
	}
	if err := h.svc.Decide(ctx, other, s.ID, DecisionUsed); code(err) != phiguard.ErrNotFound {
		t.Fatalf("other decides: %v", err)
	}
	admin := authz.Actor{TenantID: tenantA, UserID: userB, Role: authz.RoleAdmin, MFAVerified: true}
	if _, err := h.svc.Get(ctx, admin, s.ID); code(err) != phiguard.ErrNotFound {
		t.Fatalf("admin reads: %v", err)
	}
	otherTenant := clinician
	otherTenant.TenantID = tenantB
	if _, err := h.svc.Get(ctx, otherTenant, s.ID); code(err) != phiguard.ErrNotFound {
		t.Fatalf("other tenant reads: %v", err)
	}
	if e := h.aud.last(); e.Outcome != OutcomeMissing || e.ObjectID != "" {
		t.Fatalf("missing audit %+v", e)
	}
	if _, err := h.svc.Get(ctx, clinician, "not-a-uuid"); code(err) != phiguard.ErrNotFound {
		t.Fatalf("bad id: %v", err)
	}
}

// The output is sealed at rest, bound to its tenant and suggestion.
func TestSealedAtRest(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.be.reply = func(Prompt) (string, error) { return "SYNTH-SECRET-OUTPUT", nil }
	s := h.ready(t, clinician, "synthmod.summary", "SYNTH-1")
	o, err := h.store.Output(ctx, tenantA, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(o.OutputEnc, []byte("SYNTH-SECRET")) {
		t.Fatal("output stored in clear")
	}
	if _, err := fieldcrypt.Open(h.key, o.OutputEnc, OutputAAD(tenantA, s.ID)); err != nil {
		t.Fatalf("open in place: %v", err)
	}
	if _, err := fieldcrypt.Open(h.key, o.OutputEnc, OutputAAD(tenantB, s.ID)); err == nil {
		t.Fatal("opened under another tenant")
	}
	s2 := h.ready(t, clinician, "synthmod.summary", "SYNTH-1")
	if _, err := fieldcrypt.Open(h.key, o.OutputEnc, OutputAAD(tenantA, s2.ID)); err == nil {
		t.Fatal("opened as another suggestion")
	}
	// Moving one suggestion's sealed output onto another's row fails to open.
	h.store.mu.Lock()
	moved := h.store.outs[s2.ID]
	moved.OutputEnc = o.OutputEnc
	h.store.outs[s2.ID] = moved
	h.store.mu.Unlock()
	if _, err := h.svc.Get(ctx, clinician, s2.ID); code(err) != phiguard.ErrInternal {
		t.Fatalf("moved output: %v", err)
	}
	if string(OutputAAD(tenantA, s.ID)) != "ai.output:"+tenantA+":"+s.ID {
		t.Fatal("aad shape")
	}
}

// Audit events carry ids and codes, never content; and a failed audit
// write stops the request, the read and the decision.
func TestAuditHoldsNoContentAndFailsClosed(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.be.reply = func(Prompt) (string, error) { return "SYNTH-OUT-CONTENT", nil }
	s := h.ready(t, clinician, "synthmod.summary", "SYNTH-1")
	_, _ = h.svc.Request(ctx, clinician, "synthmod.summary", "SYNTH-nobody")
	for _, e := range h.aud.events {
		blob := fmt.Sprintf("%+v", e)
		for _, bad := range []string{"SYNTH note", "SYNTH-OUT", "client reports", "Summarise"} {
			if strings.Contains(blob, bad) {
				t.Fatalf("audit carries content: %s", blob)
			}
		}
	}
	h.aud.fail = true
	if _, err := h.svc.Get(ctx, clinician, s.ID); code(err) != phiguard.ErrInternal {
		t.Fatalf("Get with audit down: %v", err)
	}
	if err := h.svc.Decide(ctx, clinician, s.ID, DecisionUsed); code(err) != phiguard.ErrInternal {
		t.Fatalf("Decide with audit down: %v", err)
	}
	if row, _ := h.store.Get(ctx, tenantA, s.ID); row.Status != StatusReady {
		t.Fatalf("decided without audit: %s", row.Status)
	}
	before := len(h.store.reqs)
	if _, err := h.svc.Request(ctx, clinician, "synthmod.summary", "SYNTH-1"); code(err) != phiguard.ErrInternal {
		t.Fatalf("Request with audit down: %v", err)
	}
	if len(h.store.reqs) != before || h.svc.Drain(ctx) != 0 {
		t.Fatal("a request was queued without its audit")
	}
	// The worker: no ai.complete, no output.
	h.aud.fail = false
	s3, err := h.svc.Request(ctx, clinician, "synthmod.summary", "SYNTH-1")
	if err != nil {
		t.Fatal(err)
	}
	h.aud.fail = true
	h.svc.Drain(ctx)
	if row, _ := h.store.Get(ctx, tenantA, s3.ID); row.Status != StatusFailed || row.Code != "internal" {
		t.Fatalf("worker with audit down: %+v", row)
	}
	if _, err := h.store.Output(ctx, tenantA, s3.ID); !errors.Is(err, ErrStoreNotFound) {
		t.Fatal("output stored without its audit")
	}
	// Types print ids only.
	sg := Suggestion{ID: "id-1", Text: "SYNTH-SECRET", Fields: map[string]string{"a": "SYNTH-SECRET"}}
	pt := Part{Field: fNote, Text: "SYNTH-SECRET", Label: "SYNTH-SECRET"}
	pr := Prompt{System: "SYNTH-SECRET", User: "SYNTH-SECRET"}
	for _, v := range []any{sg, pt, pr, Output{Content: "SYNTH-SECRET"}, job{id: "x", parts: []Part{pt}}} {
		for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
			if strings.Contains(fmt.Sprintf(f, v), "SYNTH-SECRET") {
				t.Errorf("%T prints content with %s", v, f)
			}
		}
	}
}

// Output validation: text caps, choices, the fields schema.
func TestOutputValidation(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		action, reply string
		ok            bool
	}{
		{"synthmod.summary", "SYNTH fine", true},
		{"synthmod.summary", "   ", false},
		{"synthmod.summary", strings.Repeat("x", 201), false},
		{"synthmod.summary", "SYNTH \xff", false},
		{"synthmod.mood", `{"choice":"calm"}`, true},
		{"synthmod.mood", `{"choice":"furious"}`, false},
		{"synthmod.mood", `{"choice":"calm","extra":1}`, false},
		{"synthmod.mood", `{"choice":"calm","choice":"anxious"}`, false},
		{"synthmod.mood", `{"choice":"calm"} {"choice":"calm"}`, false},
		{"synthmod.mood", `calm`, false},
		{"synthmod.mood", `{"choice":null}`, false},
		{"synthmod.plan", `{"goal":"SYNTH goal","step":"SYNTH step"}`, true},
		{"synthmod.plan", `{"goal":"SYNTH goal"}`, false},
		{"synthmod.plan", `{"goal":"SYNTH","step":"SYNTH","other":"x"}`, false},
		{"synthmod.plan", `{"goal":"` + strings.Repeat("g", 51) + `","step":"s"}`, false},
		{"synthmod.plan", `{"goal":1,"step":"s"}`, false},
		{"synthmod.plan", `["goal","step"]`, false},
	}
	for _, c := range cases {
		h := newHarness(t)
		reply := c.reply
		h.be.reply = func(Prompt) (string, error) { return reply, nil }
		s, err := h.svc.Request(ctx, clinician, c.action, "SYNTH-1")
		if err != nil {
			t.Fatal(err)
		}
		h.svc.Drain(ctx)
		got, err := h.svc.Get(ctx, clinician, s.ID)
		if err != nil {
			t.Fatal(err)
		}
		if c.ok != (got.Status == StatusReady) || (!c.ok && (got.Code != string(CodeInvalidOutput) || got.Text != "" || got.Choice != "")) {
			t.Errorf("%s %q: %+v", c.action, c.reply, got)
		}
	}
}

func TestBackendFailures(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.be.reply = func(Prompt) (string, error) { return "", &phiguard.ClientError{Code: CodeUnavailable} }
	s, _ := h.svc.Request(ctx, clinician, "synthmod.summary", "SYNTH-1")
	h.svc.Drain(ctx)
	if got, _ := h.svc.Get(ctx, clinician, s.ID); got.Status != StatusFailed || got.Code != string(CodeUnavailable) {
		t.Fatalf("unavailable: %+v", got)
	}
	// A model that answers past the deadline: timeout.
	h.be.block = true
	s, _ = h.svc.Request(ctx, clinician, "synthmod.summary", "SYNTH-1")
	dctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	h.svc.Drain(dctx)
	cancel()
	if row, _ := h.store.Get(ctx, tenantA, s.ID); row.Status != StatusFailed || row.Code != string(CodeTimeout) {
		t.Fatalf("timeout: %+v", row)
	}
	if e := h.aud.last(); e.Action != ActionFailed || e.Outcome != string(CodeTimeout) {
		t.Fatalf("last %+v", e)
	}
	// The ai.failed event names the code only.
	for _, e := range h.aud.events {
		if e.Action == ActionFailed && (e.ActorUserID != "" || e.Source != "system:ai") {
			t.Fatalf("worker event %+v", e)
		}
	}
}

// Expiry: a ready suggestion past its time shows expired and no text, and
// can no longer be decided; the purge blanks it and fails stuck requests.
func TestExpiryAndPurge(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.set[SettingSuggestionTTL] = "5"
	s := h.ready(t, clinician, "synthmod.summary", "SYNTH-1")
	if s.Status != StatusReady {
		t.Fatalf("not ready: %+v", s)
	}
	d := h.ready(t, clinician, "synthmod.summary", "SYNTH-1")
	if err := h.svc.Decide(ctx, clinician, d.ID, DecisionDiscarded); err != nil {
		t.Fatal(err)
	}
	stuck, _ := h.svc.Request(ctx, clinician, "synthmod.summary", "SYNTH-1")
	if err := h.svc.PurgeJob().Run(ctx, tenantA); err != nil {
		t.Fatal(err)
	}
	if o, _ := h.store.Output(ctx, tenantA, d.ID); len(o.OutputEnc) != 0 {
		t.Fatal("decided output kept")
	}
	if o, _ := h.store.Output(ctx, tenantA, s.ID); len(o.OutputEnc) == 0 {
		t.Fatal("live output blanked")
	}
	*h.now = t0.Add(6 * time.Minute)
	got, err := h.svc.Get(ctx, clinician, s.ID)
	if err != nil || got.Status != StatusExpired || got.Text != "" {
		t.Fatalf("expired Get = %+v, %v", got, err)
	}
	if err := h.svc.Decide(ctx, clinician, s.ID, DecisionUsed); code(err) != phiguard.ErrInvalid {
		t.Fatalf("decide expired: %v", err)
	}
	*h.now = t0.Add(10 * time.Minute) // past 2 x 180 s + 1 min
	if err := h.svc.PurgeJob().Run(ctx, tenantA); err != nil {
		t.Fatal(err)
	}
	if o, _ := h.store.Output(ctx, tenantA, s.ID); len(o.OutputEnc) != 0 {
		t.Fatal("expired output kept")
	}
	if row, _ := h.store.Get(ctx, tenantA, s.ID); row.Status != StatusExpired {
		t.Fatalf("status %s", row.Status)
	}
	if row, _ := h.store.Get(ctx, tenantA, stuck.ID); row.Status != StatusFailed || row.Code != string(CodeTimeout) {
		t.Fatalf("stuck %+v", row)
	}
	// The stuck job, still in memory, is skipped by the worker.
	h.be.prompts = nil
	h.svc.Drain(ctx)
	if len(h.be.prompts) != 0 {
		t.Fatal("a purged request ran")
	}
	j := h.svc.PurgeJob()
	if j.Name != JobName || j.Every != time.Minute || System.Source() != "system:ai" {
		t.Fatalf("job %+v", j)
	}
}

func TestSettingsDeclared(t *testing.T) {
	want := map[string]string{SettingMaxPerUserPerHour: "60", SettingMaxPerTenantPerHour: "600", SettingMaxConcurrent: "1",
		SettingMaxQueued: "20", SettingRequestTimeout: "180", SettingMaxInputChars: "24000", SettingMaxOutputTokens: "1024",
		SettingSuggestionTTL: "60"}
	defs := Settings()
	if len(defs) != len(want) {
		t.Fatalf("%d settings", len(defs))
	}
	for _, d := range defs {
		if want[d.Key] != d.Default || d.Module() != "ai" {
			t.Errorf("%s default %s", d.Key, d.Default)
		}
		n, _ := strconv.Atoi(d.Default)
		if n < d.Min || n > d.Max || strings.Contains(d.Key, "enabled") {
			t.Errorf("%s bounds", d.Key)
		}
	}
	// A value out of bounds reads as the default.
	if n := intOf(context.Background(), set{SettingMaxQueued: "100000"}, tenantA, SettingMaxQueued); n != 20 {
		t.Fatalf("out of bounds read %d", n)
	}
}

func TestNewRefusesMissingDeps(t *testing.T) {
	if _, err := New(Deps{}); !errors.Is(err, ErrDeps) {
		t.Fatal(err)
	}
	if _, err := New(Deps{Registry: NewRegistry(), Store: NewMemoryStore(), Policies: pol{}, Auditor: &aud{}, FieldKey: []byte("short")}); !errors.Is(err, ErrDeps) {
		t.Fatal("short key accepted")
	}
}

// The worker runs at most ai.max_concurrent at once and stops with ctx.
func TestWorkerConcurrency(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := newHarness(t)
	h.set[SettingMaxConcurrent] = "2"
	release := make(chan struct{})
	var mu = make(chan struct{}, 1)
	mu <- struct{}{}
	running, peak := 0, 0
	h.be.reply = func(Prompt) (string, error) {
		<-mu
		running++
		if running > peak {
			peak = running
		}
		mu <- struct{}{}
		<-release
		<-mu
		running--
		mu <- struct{}{}
		return "SYNTH done", nil
	}
	var ids []string
	for i := 0; i < 5; i++ {
		s, err := h.svc.Request(ctx, clinician, "synthmod.summary", "SYNTH-1")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, s.ID)
	}
	done := make(chan struct{})
	go func() { h.svc.RunWorker(ctx); close(done) }()
	time.Sleep(50 * time.Millisecond)
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		n, _ := h.store.CountPending(ctx, tenantA)
		if n == 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	<-mu
	if peak != 2 {
		t.Fatalf("peak %d, want 2", peak)
	}
	for _, id := range ids {
		if row, _ := h.store.Get(context.Background(), tenantA, id); row.Status != StatusReady {
			t.Fatalf("%s: %s", id, row.Status)
		}
	}
}
