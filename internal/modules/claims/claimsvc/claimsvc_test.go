package claimsvc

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
	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/claimfixtures"
	"newmill-platform/internal/modules/claims/claimperm"
	"newmill-platform/internal/modules/claims/claimstore"
	"newmill-platform/internal/modules/claims/clearinghouse"
	"newmill-platform/internal/modules/claims/clearinghouse/fakech"
	"newmill-platform/internal/modules/claims/x12"
	"newmill-platform/internal/modules/claims/x837"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
)

const (
	tenant      = claimfixtures.TenantID
	adminID     = "5e000000-0000-4000-8000-0000000000f1"
	clinicianID = claimfixtures.Clinician
	otherClinID = "5e000000-0000-4000-8000-0000000000f2"
	deskID      = "5e000000-0000-4000-8000-0000000000f3"
	billingID   = "5e000000-0000-4000-8000-0000000000f4"
)

var ctx = context.Background()

type team struct{}

func (team) OnCareTeam(tenantID, clinicianUserID, clientRef string) bool {
	return tenantID == tenant && clinicianUserID == clinicianID && clientRef == claimfixtures.ClientID
}

type policies struct{ fail bool }

func (p policies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	if p.fail {
		return authz.Policy{}, errors.New("SYNTH policy failure")
	}
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}, CareTeam: team{}}, nil
}

type parties struct{}

func (parties) Batch(ctx context.Context, tenantID string) (x837.Batch, error) {
	return x837.Batch{
		Envelope: x12.Envelope{Separators: x12.DefaultSeparators, SenderQualifier: "ZZ", SenderID: "SYNTHCLINIC",
			ReceiverQualifier: "ZZ", ReceiverID: fakech.ID, AppSenderCode: "SYNTHCLINIC", AppReceiverCode: fakech.ID,
			InterchangeControl: 1, GroupControl: 1, At: time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)},
		Submitter:       x837.Submitter{Name: "SYNTH COUNSELING LLC", ID: "SYNTHCLINIC", ContactName: "SYNTH", Phone: "5555550100"},
		Receiver:        x837.Receiver{Name: "SYNTH FAKE", ID: fakech.ID},
		FirstSetControl: 1,
	}, nil
}

func (parties) Item(ctx context.Context, tenantID string, c claims.Claim) (x837.Item, error) {
	it := x837.Item{
		Billing:       x837.BillingProvider{OrgName: "SYNTH COUNSELING LLC", TaxID: "000000001", Address: x837.Address{Line1: "1 SYNTH WAY", City: "SYNTHVILLE", State: "MN", Zip: "55401"}},
		RenderingName: x837.Name{Last: "SYNTHCLINICIAN", First: "ALEX"},
		Subscriber:    x837.Person{Last: "SYNTHCLIENT", First: "JORDAN", DateOfBirth: claimfixtures.Date(1990, 1, 1), Sex: "U"},
		Payer:         x837.Payer{Name: claimfixtures.PayerName},
	}
	if c.Relationship != claims.RelationshipSelf {
		// The client is the patient; the subscriber comes from the coverage.
		it.Patient = &x837.Person{Last: "SYNTHCLIENT", First: "SAM", DateOfBirth: claimfixtures.Date(2014, 2, 3), Sex: "F"}
	}
	return it, nil
}

type env struct {
	svc   *Service
	store *claimstore.MemoryStore
	audit *audit.MemoryStore
	set   *settings.Settings
	fake  *fakech.Fake
	rec   *recorder
}

func newEnv(t *testing.T, enabled bool, opts fakech.Options) *env {
	t.Helper()
	reg := settings.NewRegistry()
	if err := reg.Register(claims.Settings()...); err != nil {
		t.Fatal(err)
	}
	set := &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
	if enabled {
		if err := set.Set(ctx, tenant, claims.SettingEnabled, "true", adminID, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	store := claimstore.NewMemoryStore()
	as := audit.NewMemoryStore()
	fake := fakech.New(opts)
	rec := &recorder{Fake: fake}
	var mu sync.Mutex
	n := 0
	svc, err := New(Deps{
		Store: store, Policies: policies{}, Writer: audit.NewWriter(as), Settings: set,
		Providers: map[string]clearinghouse.Provider{claims.ClearinghouseFake: rec}, Parties: parties{},
		Now: func() time.Time { return time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC) },
		NewID: func() (string, error) {
			mu.Lock()
			defer mu.Unlock()
			n++
			return fmt.Sprintf("5e9%05x-0000-4000-8000-000000000000", n), nil // the control number reads the first 20 hex digits
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &env{svc: svc, store: store, audit: as, set: set, fake: fake, rec: rec}
}

func actor(role authz.Role, id string) authz.Actor {
	return authz.Actor{TenantID: tenant, UserID: id, Role: role, MFAVerified: true}
}

var (
	admin        = actor(authz.RoleAdmin, adminID)
	clinician    = actor(authz.RoleClinician, clinicianID)
	offClinician = actor(authz.RoleClinician, otherClinID)
	desk         = actor(authz.RoleFrontDesk, deskID)
	billing      = actor(claimperm.RoleBilling, billingID)
)

func code(err error) phiguard.Code {
	var ce *phiguard.ClientError
	if errors.As(err, &ce) {
		return ce.Code
	}
	if err == nil {
		return ""
	}
	return "NOT A CLIENT ERROR"
}

// seed writes the payer and coverage and creates one draft claim as admin.
func (e *env) seed(t *testing.T) claims.Claim {
	t.Helper()
	if err := e.svc.PutPayer(ctx, tenant, admin, claimfixtures.Payer()); err != nil {
		t.Fatalf("PutPayer: %v", err)
	}
	if err := e.svc.PutCoverage(ctx, tenant, admin, claimfixtures.Coverage()); err != nil {
		t.Fatalf("PutCoverage: %v", err)
	}
	in := claimfixtures.Claim()
	in.ID, in.PayerID, in.TotalCents = "", "", 0
	c, err := e.svc.CreateClaim(ctx, tenant, admin, in)
	if err != nil {
		t.Fatalf("CreateClaim: %v", err)
	}
	return c
}

func TestFullCycleAsAdmin(t *testing.T) {
	e := newEnv(t, true, fakech.Options{})
	c := e.seed(t)
	if c.Status != claims.StatusDraft || c.TotalCents != 17550 || c.PayerID != claimfixtures.PayerID || c.ID == "" {
		t.Fatalf("created = %+v", c)
	}
	edit := c.Clone()
	edit.Lines[1].ChargeCents = 3000
	edit.TotalCents = 1 // ignored: the service recomputes it from the lines
	got, err := e.svc.UpdateDraft(ctx, tenant, admin, edit)
	if err != nil || got.TotalCents != 18000 {
		t.Fatalf("UpdateDraft = %+v, %v", got.TotalCents, err)
	}
	if _, err := e.svc.Submit(ctx, tenant, admin, []string{c.ID}); code(err) != phiguard.ErrInvalid {
		t.Fatalf("submit a draft: %v", err)
	}
	if err := e.svc.SetReady(ctx, tenant, admin, c.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.UpdateDraft(ctx, tenant, admin, edit); code(err) != phiguard.ErrInvalid {
		t.Fatalf("edit a ready claim: %v", err)
	}
	sub, err := e.svc.Submit(ctx, tenant, admin, []string{c.ID})
	if err != nil || sub == "" {
		t.Fatalf("Submit = %q, %v", sub, err)
	}
	if got, _ := e.svc.GetClaim(ctx, tenant, admin, c.ID); got.Status != claims.StatusSubmitted {
		t.Fatalf("after submit = %q", got.Status)
	}
	res, err := e.svc.Poll(ctx, tenant, admin)
	if err != nil {
		t.Fatal(err)
	}
	if res != (PollResult{Accepted: 1, Remittances: 1}) {
		t.Fatalf("Poll = %+v", res)
	}
	got, _ = e.svc.GetClaim(ctx, tenant, admin, c.ID)
	if got.Status != claims.StatusPaid {
		t.Fatalf("after poll = %q", got.Status)
	}
	rs, err := e.svc.ListRemittances(ctx, tenant, admin, c.ID)
	if err != nil || len(rs) != 1 || rs[0].PaidCents != 14400 || rs[0].PatientRespCents != 3600 || !rs[0].Synthetic {
		t.Fatalf("remits = %+v, %v", rs, err)
	}
	// Polling again finds nothing and changes nothing.
	if res, _ := e.svc.Poll(ctx, tenant, admin); res != (PollResult{}) {
		t.Fatalf("second poll = %+v", res)
	}
	checkAudit(t, e)
}

// checkAudit verifies the chain and that no event carries a P1+ value.
func checkAudit(t *testing.T, e *env) {
	t.Helper()
	events, _ := e.audit.All(ctx, tenant)
	if ok, bad := audit.Verify(events); !ok {
		t.Fatalf("audit chain broken at %d", bad)
	}
	if len(events) == 0 {
		t.Fatal("nothing audited")
	}
	sensitive := []string{claimfixtures.MemberID, claimfixtures.ClientID, "F41", "90837", "SYNTHCLIENT", "17550", "175.5"}
	for _, ev := range events {
		text := strings.Join([]string{ev.ActorUserID, ev.Action, ev.ObjectType, ev.ObjectID, ev.Outcome, ev.Source}, "|")
		for _, v := range sensitive {
			if strings.Contains(text, v) {
				t.Errorf("audit event %q carries a P1+ value", ev.Action)
			}
		}
	}
}

func TestDenialAndRejection(t *testing.T) {
	e := newEnv(t, true, fakech.Options{DenyCode: "90785"})
	c := e.seed(t)
	_ = e.svc.SetReady(ctx, tenant, admin, c.ID, true)
	if _, err := e.svc.Submit(ctx, tenant, admin, []string{c.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Poll(ctx, tenant, admin); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.GetClaim(ctx, tenant, admin, c.ID); got.Status != claims.StatusPartiallyPaid {
		t.Fatalf("status = %q", got.Status)
	}

	// A payer rejection: drain the fake's own answers and apply a
	// synthetic 277CA that rejects the claim.
	e2 := newEnv(t, true, fakech.Options{})
	c2 := e2.seed(t)
	_ = e2.svc.SetReady(ctx, tenant, admin, c2.ID, true)
	if _, err := e2.svc.Submit(ctx, tenant, admin, []string{c2.ID}); err != nil {
		t.Fatal(err)
	}
	_, _ = e2.fake.Acknowledgements(ctx, tenant) // drop the fake's own answers
	_, _ = e2.fake.Remittances(ctx, tenant)
	// The service applies a 277CA rejection.
	if err := e2.svc.applyAck(ctx, tenant, admin, clearinghouse.File{Kind: clearinghouse.Kind277CA, Data: rejection277(t, c2.ID)}, &PollResult{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e2.svc.GetClaim(ctx, tenant, admin, c2.ID); got.Status != claims.StatusRejected {
		t.Fatalf("status = %q", got.Status)
	}
	if err := e2.svc.SetReady(ctx, tenant, admin, c2.ID, false); err != nil {
		t.Fatalf("rejected back to draft: %v", err)
	}
	if got, _ := e2.svc.GetClaim(ctx, tenant, admin, c2.ID); got.Status != claims.StatusDraft {
		t.Fatalf("status = %q", got.Status)
	}
}

func rejection277(t *testing.T, claimID string) []byte {
	t.Helper()
	w, err := x12.NewWriter(x12.Envelope{Separators: x12.DefaultSeparators, SenderQualifier: "ZZ", SenderID: "SYNTH",
		ReceiverQualifier: "ZZ", ReceiverID: "SYNTH", AppSenderCode: "SYNTH", AppReceiverCode: "SYNTH",
		FunctionalID: "HN", Version: "005010X214", InterchangeControl: 9, GroupControl: 9, At: time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	w.Begin("277", 1)
	w.Seg("HL", "1", "", "PT")
	w.Seg("TRN", "2", claims.PatientControlNumber(claimID))
	w.Seg("STC", w.Comp("A7", "562"), "20261121", "U", "175.5")
	w.End()
	out, err := w.Finish()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestModuleOff(t *testing.T) {
	e := newEnv(t, false, fakech.Options{})
	if err := e.svc.PutPayer(ctx, tenant, admin, claimfixtures.Payer()); code(err) != phiguard.ErrForbidden {
		t.Fatalf("PutPayer with the module off: %v", err)
	}
	in := claimfixtures.Claim()
	if _, err := e.svc.CreateClaim(ctx, tenant, admin, in); code(err) != phiguard.ErrForbidden {
		t.Fatalf("CreateClaim with the module off: %v", err)
	}
	if ok, err := e.svc.ClaimsWillBeFiled(ctx, tenant, admin, claimfixtures.ClientID); ok || err != nil {
		t.Fatalf("ClaimsWillBeFiled with the module off = %v, %v", ok, err)
	}
}

func TestClaimsWillBeFiled(t *testing.T) {
	e := newEnv(t, true, fakech.Options{})
	if ok, err := e.svc.ClaimsWillBeFiled(ctx, tenant, admin, claimfixtures.ClientID); ok || err != nil {
		t.Fatalf("no coverage = %v, %v", ok, err)
	}
	e.seed(t)
	cases := []struct {
		name string
		a    authz.Actor
		want bool
		code phiguard.Code
	}{
		{"admin", admin, true, ""},
		{"clinician on the care team", clinician, true, ""},
		{"clinician off the care team", offClinician, false, phiguard.ErrNotFound},
		{"front desk", desk, false, phiguard.ErrNotFound},
		{"billing (not yet a core role)", billing, false, phiguard.ErrNotFound},
		{"disabled admin", func() authz.Actor { a := admin; a.Disabled = true; return a }(), false, phiguard.ErrNotFound},
		{"admin without MFA", func() authz.Actor { a := admin; a.MFAVerified = false; return a }(), false, phiguard.ErrNotFound},
		{"admin of another tenant", func() authz.Actor { a := admin; a.TenantID = claimfixtures.OtherTenant; return a }(), false, phiguard.ErrNotFound},
	}
	for _, c := range cases {
		ok, err := e.svc.ClaimsWillBeFiled(ctx, tenant, c.a, claimfixtures.ClientID)
		if ok != c.want || code(err) != c.code {
			t.Errorf("%s = %v, %v; want %v, %q", c.name, ok, err, c.want, c.code)
		}
	}
	// Coverage that ended yesterday does not count.
	cov := claimfixtures.Coverage()
	end := claimfixtures.Date(2026, 11, 19)
	cov.EffectiveTo = &end
	if err := e.svc.PutCoverage(ctx, tenant, admin, cov); err != nil {
		t.Fatal(err)
	}
	if ok, _ := e.svc.ClaimsWillBeFiled(ctx, tenant, admin, claimfixtures.ClientID); ok {
		t.Fatal("expired coverage counted")
	}
	end = claimfixtures.Date(2026, 11, 20)
	if err := e.svc.PutCoverage(ctx, tenant, admin, cov); err != nil {
		t.Fatal(err)
	}
	if ok, _ := e.svc.ClaimsWillBeFiled(ctx, tenant, admin, claimfixtures.ClientID); !ok {
		t.Fatal("coverage ending today not counted")
	}
	// Another client has none.
	if ok, _ := e.svc.ClaimsWillBeFiled(ctx, tenant, admin, "5e000000-0000-4000-8000-0000000000c9"); ok {
		t.Fatal("client without coverage reported as filed")
	}
}

// TestPerRolePermissions runs every operation as every role against a seeded
// claim and checks the answer.
func TestPerRolePermissions(t *testing.T) {
	type op struct {
		name string
		run  func(e *env, a authz.Actor, claimID string) error
	}
	ops := []op{
		{"GetClaim", func(e *env, a authz.Actor, id string) error { _, err := e.svc.GetClaim(ctx, tenant, a, id); return err }},
		{"ListClaims", func(e *env, a authz.Actor, id string) error {
			_, err := e.svc.ListClaims(ctx, tenant, a, claimfixtures.ClientID)
			return err
		}},
		{"ListRemittances", func(e *env, a authz.Actor, id string) error {
			_, err := e.svc.ListRemittances(ctx, tenant, a, id)
			return err
		}},
		{"ListCoverage", func(e *env, a authz.Actor, id string) error {
			_, err := e.svc.ListCoverage(ctx, tenant, a, claimfixtures.ClientID)
			return err
		}},
		{"CreateClaim", func(e *env, a authz.Actor, id string) error {
			_, err := e.svc.CreateClaim(ctx, tenant, a, claimfixtures.Claim())
			return err
		}},
		{"UpdateDraft", func(e *env, a authz.Actor, id string) error {
			c, _, _ := e.store.GetClaim(ctx, tenant, id)
			_, err := e.svc.UpdateDraft(ctx, tenant, a, c)
			return err
		}},
		{"SetReady", func(e *env, a authz.Actor, id string) error { return e.svc.SetReady(ctx, tenant, a, id, true) }},
		{"Submit", func(e *env, a authz.Actor, id string) error {
			_, _ = e.store.SetStatus(ctx, tenant, id, claims.StatusDraft, claims.StatusReady, time.Now())
			_, err := e.svc.Submit(ctx, tenant, a, []string{id})
			return err
		}},
		{"Poll", func(e *env, a authz.Actor, id string) error { _, err := e.svc.Poll(ctx, tenant, a); return err }},
		{"PutCoverage", func(e *env, a authz.Actor, id string) error {
			return e.svc.PutCoverage(ctx, tenant, a, claimfixtures.Coverage())
		}},
		{"PutPayer", func(e *env, a authz.Actor, id string) error {
			return e.svc.PutPayer(ctx, tenant, a, claimfixtures.Payer())
		}},
	}
	// The expected code per role and operation; "" is allowed.
	nf, fb := phiguard.ErrNotFound, phiguard.ErrForbidden
	want := map[string]map[string]phiguard.Code{
		"admin": {},
		"clinician on team": {"CreateClaim": fb, "UpdateDraft": nf, "SetReady": nf, "Submit": nf, "Poll": fb,
			"PutCoverage": fb, "PutPayer": fb},
		"clinician off team": {"GetClaim": nf, "ListClaims": nf, "ListRemittances": nf, "ListCoverage": nf,
			"CreateClaim": fb, "UpdateDraft": nf, "SetReady": nf, "Submit": nf, "Poll": fb, "PutCoverage": fb, "PutPayer": fb},
		"front desk": {"GetClaim": nf, "ListClaims": nf, "ListRemittances": nf, "ListCoverage": nf,
			"CreateClaim": fb, "UpdateDraft": nf, "SetReady": nf, "Submit": nf, "Poll": fb, "PutCoverage": fb, "PutPayer": fb},
		"billing": {"GetClaim": nf, "ListClaims": nf, "ListRemittances": nf, "ListCoverage": nf,
			"CreateClaim": fb, "UpdateDraft": nf, "SetReady": nf, "Submit": nf, "Poll": fb, "PutCoverage": fb, "PutPayer": fb},
		"other tenant": {"GetClaim": nf, "ListClaims": nf, "ListRemittances": nf, "ListCoverage": nf,
			"CreateClaim": nf, "UpdateDraft": nf, "SetReady": nf, "Submit": nf, "Poll": nf, "PutCoverage": nf, "PutPayer": nf},
	}
	foreign := admin
	foreign.TenantID = claimfixtures.OtherTenant
	actors := map[string]authz.Actor{"admin": admin, "clinician on team": clinician, "clinician off team": offClinician,
		"front desk": desk, "billing": billing, "other tenant": foreign}
	for role, a := range actors {
		for _, o := range ops {
			e := newEnv(t, true, fakech.Options{})
			c := e.seed(t)
			err := o.run(e, a, c.ID)
			if got, w := code(err), want[role][o.name]; got != w {
				t.Errorf("%s %s = %q (%v), want %q", role, o.name, got, err, w)
			}
			if err != nil && err.Error() != string(code(err)) {
				t.Errorf("%s %s: error text %q is more than its code", role, o.name, err.Error())
			}
		}
	}
}

// TestDiagnosisDecisionIsP2 checks the second decision diagnosis reads and
// writes pass: P2 on authz.ObjectClaimDiagnosis. Only admin may write; reads
// follow P2 (admin, and a clinician on the care team). The permission table
// already refuses most of these roles first, so the decision is also checked
// on its own, per role.
func TestDiagnosisDecisionIsP2(t *testing.T) {
	type want struct{ write, read phiguard.Code }
	nf, fb := phiguard.ErrNotFound, phiguard.ErrForbidden
	foreign := admin
	foreign.TenantID = claimfixtures.OtherTenant
	cases := []struct {
		name string
		a    authz.Actor
		w    want
	}{
		{"admin", admin, want{"", ""}},
		{"clinician on team", clinician, want{fb, ""}},
		{"clinician off team", offClinician, want{fb, fb}},
		{"front desk", desk, want{fb, fb}},
		{"billing (not yet a core role)", billing, want{fb, fb}},
		{"other tenant", foreign, want{nf, nf}},
	}
	for _, c := range cases {
		e := newEnv(t, true, fakech.Options{})
		cl := e.seed(t)
		if got := code(e.svc.checkDiagnosis(ctx, tenant, c.a, authz.ActionWrite, cl.ID, cl.ClientRef, false)); got != c.w.write {
			t.Errorf("%s write = %q, want %q", c.name, got, c.w.write)
		}
		if got := code(e.svc.checkDiagnosis(ctx, tenant, c.a, authz.ActionRead, cl.ID, cl.ClientRef, false)); got != c.w.read {
			t.Errorf("%s read = %q, want %q", c.name, got, c.w.read)
		}
	}

	// The service routes diagnosis writes through it: CreateClaim and
	// UpdateDraft by an admin leave an allowed write on claim_diagnosis in the
	// audit chain, and a denied one is recorded as denied.
	e := newEnv(t, true, fakech.Options{})
	cl := e.seed(t)
	if _, err := e.svc.UpdateDraft(ctx, tenant, admin, cl); err != nil {
		t.Fatalf("UpdateDraft: %v", err)
	}
	if _, err := e.svc.GetClaim(ctx, tenant, admin, cl.ID); err != nil {
		t.Fatalf("GetClaim: %v", err)
	}
	if _, err := e.svc.ListClaims(ctx, tenant, admin, cl.ClientRef); err != nil {
		t.Fatalf("ListClaims: %v", err)
	}
	_ = e.svc.checkDiagnosis(ctx, tenant, clinician, authz.ActionWrite, cl.ID, cl.ClientRef, false)
	events, err := e.audit.All(ctx, tenant)
	if err != nil {
		t.Fatal(err)
	}
	var allowed, denied int
	for _, ev := range events {
		if ev.ObjectType != authz.ObjectClaimDiagnosis {
			continue
		}
		switch ev.Outcome {
		case "allowed":
			allowed++
		case "denied":
			denied++
		}
	}
	// Four allowed (create in seed, update, get, list: the default switches
	// audit reads) and one denied write.
	if allowed != 4 || denied != 1 {
		t.Fatalf("claim_diagnosis audit events: %d allowed, %d denied; want 4 and 1", allowed, denied)
	}
}

func TestDependencyFailuresFailClosed(t *testing.T) {
	e := newEnv(t, true, fakech.Options{})
	c := e.seed(t)
	e.svc.d.Policies = policies{fail: true}
	g := e.svc
	g.guard, _ = newGuardFor(e)
	if _, err := g.GetClaim(ctx, tenant, admin, c.ID); code(err) != phiguard.ErrInternal {
		t.Fatalf("policy failure = %v", err)
	}
	if _, err := New(Deps{}); !errors.Is(err, ErrMissingDependency) {
		t.Fatalf("New(empty) = %v", err)
	}
	e2 := newEnv(t, true, fakech.Options{})
	c2 := e2.seed(t)
	_ = e2.svc.SetReady(ctx, tenant, admin, c2.ID, true)
	e2.svc.d.Providers = map[string]clearinghouse.Provider{}
	if _, err := e2.svc.Submit(ctx, tenant, admin, []string{c2.ID}); code(err) != phiguard.ErrInternal {
		t.Fatalf("no provider = %v", err)
	}
	if got, _ := e2.svc.GetClaim(ctx, tenant, admin, c2.ID); got.Status != claims.StatusReady {
		t.Fatalf("status moved without a submission: %q", got.Status)
	}
}

func newGuardFor(e *env) (*guard.Guard, error) {
	return guard.New(e.svc.d.Policies, audit.NewWriter(e.audit), source)
}
