package claimsvc

import (
	"context"
	"strings"
	"sync"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/claimfixtures"
	"newmill-platform/internal/modules/claims/clearinghouse/fakech"
	"newmill-platform/internal/phiguard"
)

// recorder is the fake clearinghouse, keeping each 837 it is handed.
type recorder struct {
	*fakech.Fake
	mu   sync.Mutex
	sent [][]byte
}

func (r *recorder) Submit(ctx context.Context, tenantID string, batch []byte) (string, error) {
	r.mu.Lock()
	r.sent = append(r.sent, append([]byte(nil), batch...))
	r.mu.Unlock()
	return r.Fake.Submit(ctx, tenantID, batch)
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sent)
}

// seedDependent writes the payer and the dependent coverage, and creates a
// ready claim for the client as the subscriber's child.
func (e *env) seedDependent(t *testing.T) claims.Claim {
	t.Helper()
	if err := e.svc.PutPayer(ctx, tenant, admin, claimfixtures.Payer()); err != nil {
		t.Fatalf("PutPayer: %v", err)
	}
	if err := e.svc.PutCoverage(ctx, tenant, admin, claimfixtures.DependentCoverage()); err != nil {
		t.Fatalf("PutCoverage: %v", err)
	}
	in := claimfixtures.Claim()
	in.ID, in.PayerID, in.TotalCents = "", "", 0
	in.Relationship = claims.RelationshipChild
	c, err := e.svc.CreateClaim(ctx, tenant, admin, in)
	if err != nil {
		t.Fatalf("CreateClaim: %v", err)
	}
	if err := e.svc.SetReady(ctx, tenant, admin, c.ID, true); err != nil {
		t.Fatal(err)
	}
	return c
}

// A dependent's claim names the coverage's subscriber in loop 2010BA, not
// what Parties offers, and the client as the patient in 2000C.
func TestSubmitUsesCoverageSubscriber(t *testing.T) {
	e := newEnv(t, true, fakech.Options{})
	c := e.seedDependent(t)
	if _, err := e.svc.Submit(ctx, tenant, admin, []string{c.ID}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if e.rec.count() != 1 {
		t.Fatalf("%d files sent", e.rec.count())
	}
	s := string(e.rec.sent[0])
	for _, want := range []string{
		"NM1*IL*1*SYNTHPARENT*RILEY*Q**JR*MI*" + claimfixtures.MemberID + "~",
		"N3*2 SYNTH ST*UNIT 3~", "N4*SYNTHVILLE*MN*55401~", "DMG*D8*19840709*F~",
		"PAT*19~", "NM1*QC*1*SYNTHCLIENT*SAM~",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("837 lacks %q", want)
		}
	}
	if strings.Contains(s, "JORDAN") {
		t.Error("837 names Parties' subscriber on a dependent's claim")
	}
	checkAudit(t, e)
}

// Without a coverage that matches the claim (payer, member id, relationship,
// active on the service date) and carries a subscriber, nothing is sent.
func TestSubmitWithoutMatchingSubscriberFailsClosed(t *testing.T) {
	for name, edit := range map[string]func(e *env, c *claims.Claim){
		"other relationship": func(e *env, c *claims.Claim) { c.Relationship = claims.RelationshipSpouse },
		"other member id":    func(e *env, c *claims.Claim) { c.MemberID = "SYNTHM0009" },
		"coverage ended": func(e *env, c *claims.Claim) {
			if _, err := e.svc.EndCoverage(ctx, tenant, admin, claimfixtures.ClientID, claimfixtures.DependentCoverageID,
				claimfixtures.Date(2026, 10, 31)); err != nil {
				t.Fatal(err)
			}
		},
	} {
		e := newEnv(t, true, fakech.Options{})
		c := e.seedDependent(t)
		edit(e, &c)
		if c.Relationship != claims.RelationshipChild || c.MemberID != claimfixtures.MemberID {
			// Write the edit straight to the store: the claim is ready.
			if _, err := e.store.SetStatus(ctx, tenant, c.ID, claims.StatusReady, claims.StatusDraft, c.UpdatedAt); err != nil {
				t.Fatal(err)
			}
			if _, err := e.svc.UpdateDraft(ctx, tenant, admin, c); err != nil {
				t.Fatalf("%s: UpdateDraft: %v", name, err)
			}
			if err := e.svc.SetReady(ctx, tenant, admin, c.ID, true); err != nil {
				t.Fatal(err)
			}
		}
		_, err := e.svc.Submit(ctx, tenant, admin, []string{c.ID})
		if code(err) != phiguard.ErrInvalid {
			t.Errorf("%s: Submit = %v", name, err)
		}
		if e.rec.count() != 0 {
			t.Errorf("%s: a file was sent", name)
		}
		if got, _, _ := e.store.GetClaim(ctx, tenant, c.ID); got.Status != claims.StatusReady {
			t.Errorf("%s: claim moved to %s", name, got.Status)
		}
	}
}

// The service takes the block on create and keeps it through EndCoverage;
// the store's rule (required unless self, absent on self) is the service's.
func TestPutCoverageSubscriber(t *testing.T) {
	e := newEnv(t, true, fakech.Options{})
	if err := e.svc.PutPayer(ctx, tenant, admin, claimfixtures.Payer()); err != nil {
		t.Fatal(err)
	}
	noSub := claimfixtures.DependentCoverage()
	noSub.Subscriber = nil
	if err := e.svc.PutCoverage(ctx, tenant, admin, noSub); code(err) != phiguard.ErrInvalid {
		t.Fatalf("dependent without subscriber: %v", err)
	}
	selfSub := claimfixtures.Coverage()
	sub := claimfixtures.Subscriber()
	selfSub.Subscriber = &sub
	if err := e.svc.PutCoverage(ctx, tenant, admin, selfSub); code(err) != phiguard.ErrInvalid {
		t.Fatalf("self with subscriber: %v", err)
	}
	bad := claimfixtures.DependentCoverage()
	bad.Subscriber.Address.State = "ZZ"
	if err := e.svc.PutCoverage(ctx, tenant, admin, bad); code(err) != phiguard.ErrInvalid {
		t.Fatalf("bad state: %v", err)
	}
	if err := e.svc.PutCoverage(ctx, tenant, admin, claimfixtures.DependentCoverage()); err != nil {
		t.Fatalf("PutCoverage: %v", err)
	}
	got, err := e.svc.EndCoverage(ctx, tenant, admin, claimfixtures.ClientID, claimfixtures.DependentCoverageID,
		claimfixtures.Date(2026, 12, 31))
	if err != nil || got.Subscriber == nil || *got.Subscriber != claimfixtures.Subscriber() {
		t.Fatalf("EndCoverage = %+v, %v", got.Subscriber, err)
	}
}

// ListCoverage returns the subscriber to the roles whose P1 decision allows
// it and to no other: the others get their refusal code and nothing else.
func TestListCoverageSubscriberPerRole(t *testing.T) {
	foreign := admin
	foreign.TenantID = claimfixtures.OtherTenant
	nf := phiguard.ErrNotFound
	for role, tc := range map[string]struct {
		a    authz.Actor
		want phiguard.Code
	}{
		"admin":              {admin, ""},
		"clinician on team":  {clinician, ""},
		"clinician off team": {offClinician, nf},
		"front desk":         {desk, nf},
		"billing":            {billing, nf},
		"other tenant":       {foreign, nf},
	} {
		e := newEnv(t, true, fakech.Options{})
		e.seedDependent(t)
		list, err := e.svc.ListCoverage(ctx, tenant, tc.a, claimfixtures.ClientID)
		if code(err) != tc.want {
			t.Errorf("%s: ListCoverage = %v, want %q", role, err, tc.want)
			continue
		}
		if tc.want != "" {
			if list != nil {
				t.Errorf("%s: refused, yet got coverage", role)
			}
			continue
		}
		if len(list) != 1 || list[0].Subscriber == nil || *list[0].Subscriber != claimfixtures.Subscriber() {
			t.Errorf("%s: subscriber = %+v", role, list)
		}
	}
}
