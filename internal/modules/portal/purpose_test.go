package portal_test

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalfixtures"
	"newmill-platform/internal/phiguard"
)

func okRef(context.Context, authz.Actor, string, string) error { return nil }

func serveNothing(http.ResponseWriter, *http.Request, portal.Opened) {}

func goodPurpose() portal.Purpose {
	return portal.Purpose{Key: "synth.thing", Label: "SYNTH thing", Verify: portal.VerifyNone, Shows: phiguard.P0,
		Authorize: okRef, CheckRef: okRef, Serve: serveNothing}
}

func TestPurposeRegisterRefusals(t *testing.T) {
	cases := map[string]func(p *portal.Purpose){
		"empty key":           func(p *portal.Purpose) { p.Key = "" },
		"no module part":      func(p *portal.Purpose) { p.Key = "thing" },
		"upper case":          func(p *portal.Purpose) { p.Key = "Synth.thing" },
		"one-letter module":   func(p *portal.Purpose) { p.Key = "s.thing" },
		"two dots":            func(p *portal.Purpose) { p.Key = "synth.a.b" },
		"nil CheckRef":        func(p *portal.Purpose) { p.CheckRef = nil },
		"nil Serve":           func(p *portal.Purpose) { p.Serve = nil },
		"nil Authorize":       func(p *portal.Purpose) { p.Authorize = nil },
		"lifetime over max":   func(p *portal.Purpose) { p.MaxLifetime = portal.MaxLinkLifetime + time.Second },
		"lifetime below zero": func(p *portal.Purpose) { p.MaxLifetime = -time.Second },
		"unknown verifier":    func(p *portal.Purpose) { p.Verify = "sms" },
		"empty verifier":      func(p *portal.Purpose) { p.Verify = "" },
		"P1 without verifier": func(p *portal.Purpose) { p.Shows = phiguard.P1 },
		"P2 without verifier": func(p *portal.Purpose) { p.Shows = phiguard.P2 },
		"unknown class":       func(p *portal.Purpose) { p.Shows = phiguard.P3 + 1 },
	}
	for name, mutate := range cases {
		ps := portal.NewPurposes()
		p := goodPurpose()
		mutate(&p)
		if err := ps.Register(p); !errors.Is(err, portal.ErrPurposeInvalid) {
			t.Errorf("%s: Register = %v", name, err)
		}
		if _, ok := ps.Lookup(p.Key); ok {
			t.Errorf("%s: registered anyway", name)
		}
	}
	ps := portal.NewPurposes()
	if err := ps.Register(goodPurpose()); err != nil {
		t.Fatal(err)
	}
	if err := ps.Register(goodPurpose()); !errors.Is(err, portal.ErrPurposeDuplicate) {
		t.Fatalf("duplicate: %v", err)
	}
	p1 := goodPurpose()
	p1.Key, p1.Shows, p1.Verify = "synth.private", phiguard.P1, portal.VerifyBirthDate
	if err := ps.Register(p1); err != nil {
		t.Fatalf("P1 with a verifier: %v", err)
	}
	got, ok := ps.Lookup("synth.thing")
	if !ok || got.MaxLifetime != portal.MaxLinkLifetime || got.Label != "SYNTH thing" {
		t.Fatal("lookup or default lifetime")
	}
	if keys := ps.Keys(); len(keys) != 2 || keys[0] != "synth.private" {
		t.Fatalf("keys %v", keys)
	}
}

func TestPurposesFreeze(t *testing.T) {
	ps := portal.NewPurposes()
	if err := ps.Register(goodPurpose()); err != nil {
		t.Fatal(err)
	}
	if ps.Frozen() {
		t.Fatal("frozen too early")
	}
	ps.Freeze()
	ps.Freeze()
	p := goodPurpose()
	p.Key = "synth.later"
	if err := ps.Register(p); !errors.Is(err, portal.ErrPurposesFrozen) || !ps.Frozen() {
		t.Fatalf("register after freeze: %v", err)
	}
	if _, ok := ps.Lookup("synth.thing"); !ok {
		t.Fatal("lookup after freeze")
	}
	var nilReg *portal.Purposes
	if _, ok := nilReg.Lookup("synth.thing"); ok || nilReg.Register(goodPurpose()) == nil {
		t.Fatal("nil registry")
	}
}

// TestMakeLinkFor: the purpose's gate op, CheckRef and lifetime cap decide,
// and the link copies the purpose's key and verifier.
func TestMakeLinkFor(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := goodPurpose()
	p.MaxLifetime = 2 * 24 * time.Hour
	tok, l, err := e.svc.MakeLinkFor(ctx, e.staff, p, e.client, "", 0)
	if err != nil || tok == "" || l.Purpose != "synth.thing" || l.Verify != portal.VerifyNone || l.RefID != "" {
		t.Fatalf("MakeLinkFor: %v", err)
	}
	if got := l.ExpiresAt.Sub(l.CreatedAt); got != p.MaxLifetime {
		t.Fatalf("default lifetime not cut to the purpose's: %v", got)
	}
	if _, _, err := e.svc.MakeLinkFor(ctx, e.staff, p, e.client, "", 3*24*time.Hour); err != portal.ErrBadRequest {
		t.Fatalf("lifetime over the purpose's: %v", err)
	}
	refused := p
	refused.CheckRef = func(context.Context, authz.Actor, string, string) error { return portal.ErrMissing }
	if _, _, err := e.svc.MakeLinkFor(ctx, e.staff, refused, e.client, "", 0); err != portal.ErrMissing {
		t.Fatalf("CheckRef refusal: %v", err)
	}
	broken := p
	broken.CheckRef = func(context.Context, authz.Actor, string, string) error { return errors.New("SYNTH db down") }
	if _, _, err := e.svc.MakeLinkFor(ctx, e.staff, broken, e.client, "", 0); err != portal.ErrInternal {
		t.Fatalf("CheckRef failure: %v", err)
	}
	other := p
	other.Authorize = func(context.Context, authz.Actor, string, string) error { return portal.ErrForbidden }
	if _, _, err := e.svc.MakeLinkFor(ctx, e.staff, other, e.client, "", 0); err != portal.ErrForbidden {
		t.Fatalf("Authorize refusal: %v", err)
	}
	// The portal's baseline comes before any Authorize: no MFA, disabled or
	// no user id is refused even by a purpose that allows everyone.
	for name, a := range map[string]authz.Actor{
		"no MFA":   {TenantID: e.tenant, UserID: e.staff.UserID, Role: e.staff.Role},
		"disabled": {TenantID: e.tenant, UserID: e.staff.UserID, Role: e.staff.Role, MFAVerified: true, Disabled: true},
		"no user":  {TenantID: e.tenant, Role: e.staff.Role, MFAVerified: true},
	} {
		if _, _, err := e.svc.MakeLinkFor(ctx, a, p, e.client, "", 0); err != portal.ErrForbidden {
			t.Errorf("baseline %s: %v", name, err)
		}
	}
	// Intake's CheckRef: a form of another clinic is refused.
	if _, _, err := e.svc.MakeLink(ctx, e.staff, e.client, e.otherFm.ID, 0); err != portal.ErrBadRequest {
		t.Fatalf("intake with another clinic's form: %v", err)
	}
}

func completeEnv(t *testing.T) (*env, portal.Link) {
	t.Helper()
	e := newEnv(t)
	_, l := e.link()
	return e, l
}

// TestCompleteAllOrNothing: a failing write leaves the link open and keeps
// no submission; a write that works uses it; a second Complete is refused
// without running its write.
func TestCompleteAllOrNothing(t *testing.T) {
	e, l := completeEnv(t)
	ctx := context.Background()
	boom := errors.New("SYNTH write failed")
	sub := portal.Submission{ID: portalfixtures.NewID(), TenantID: e.tenant, LinkID: l.ID, ClientID: e.client, FormID: e.form.ID,
		FormVersion: e.form.Version, Answers: portalfixtures.SampleAnswers(), SubmittedAt: e.clock.Now(), Synthetic: true}
	err := e.svc.Complete(ctx, l, func(tx pgx.Tx) error {
		if err := e.store.InsertSubmission(ctx, tx, sub); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("failing write: %v", err)
	}
	if got, _ := e.store.LinkByID(ctx, e.tenant, l.ID); got.UsedAt != nil {
		t.Fatal("failing write used the link")
	}
	if subs, _ := e.store.SubmissionsForClient(ctx, e.tenant, e.client); len(subs) != 0 {
		t.Fatal("failing write kept its submission")
	}
	if len(e.outcomes(e.tenant, portal.AuditLinkUsed)) != 0 {
		t.Fatal("failing write audited a use")
	}
	if err := e.svc.Complete(ctx, l, func(tx pgx.Tx) error { return e.store.InsertSubmission(ctx, tx, sub) }); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if got, _ := e.store.LinkByID(ctx, e.tenant, l.ID); got.UsedAt == nil {
		t.Fatal("link not used")
	}
	ran := false
	if err := e.svc.Complete(ctx, l, func(pgx.Tx) error { ran = true; return nil }); err != portal.ErrLinkRefused || ran {
		t.Fatalf("second Complete: %v (write ran %v)", err, ran)
	}
	if got := e.outcomes(e.tenant, portal.AuditLinkUsed); len(got) != 2 || got[0] != portal.OutcomeAllowed || got[1] != portal.ReasonUsed {
		t.Fatalf("used outcomes %v", got)
	}
}

// TestCompleteConcurrentOneUse: of many Completes racing for one link,
// exactly one runs its write and wins.
func TestCompleteConcurrentOneUse(t *testing.T) {
	e, l := completeEnv(t)
	ctx := context.Background()
	var wins, writes atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			err := e.svc.Complete(ctx, l, func(pgx.Tx) error {
				writes.Add(1)
				time.Sleep(time.Millisecond)
				return nil
			})
			if err == nil {
				wins.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 || writes.Load() != 1 {
		t.Fatalf("%d wins, %d writes", wins.Load(), writes.Load())
	}
}

// TestRevokeUsesPurposeAuthorize: revoking asks the link's purpose's
// Authorize (intake's asks the gate OpMakeLink); a purpose the build does
// not know cannot be revoked.
func TestRevokeUsesPurposeAuthorize(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	_, l := e.link()
	e.gate.asked = nil
	if err := e.svc.RevokeLink(ctx, e.staff, l.ID); err != nil {
		t.Fatal(err)
	}
	if len(e.gate.asked) != 1 || e.gate.asked[0] != portal.OpMakeLink {
		t.Fatalf("asked %v", e.gate.asked)
	}
	_, other, err := e.svc.MakeLinkFor(ctx, e.staff, goodPurpose(), e.client, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RevokeLink(ctx, e.staff, other.ID); err != portal.ErrForbidden {
		t.Fatalf("revoke of an unregistered purpose: %v", err)
	}
	p := goodPurpose()
	list, err := e.svc.LinksFor(ctx, e.staff, e.client, &p)
	if err != nil || len(list) != 1 || list[0].Purpose != "synth.thing" {
		t.Fatalf("LinksFor: %v", err)
	}
}
