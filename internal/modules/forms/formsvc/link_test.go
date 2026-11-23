package formsvc_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/forms"
	"newmill-platform/internal/modules/forms/formsvc"
	"newmill-platform/internal/phiguard"
)

// portalLink is a fake portal: Complete runs write once, then the link is
// used and every later Complete is refused, as the portal's is.
type portalLink struct {
	used  bool
	fail  error // returned instead of running write
	calls int
}

func (p *portalLink) complete(ctx context.Context, write func(tx pgx.Tx) error) error {
	p.calls++
	if p.fail != nil {
		return p.fail
	}
	if p.used {
		return formsvc.ErrLinkClosed
	}
	if err := write(nil); err != nil {
		return err
	}
	p.used = true
	return nil
}

// draft starts a draft response for cust-1, with no answers.
func (e *env) draft(t *testing.T, v forms.Version) forms.Response {
	t.Helper()
	r, err := e.svc.StartResponse(context.Background(), e.clin, formsvc.StartInput{VersionID: v.ID, OwnerType: "customer", OwnerID: "cust-1"})
	if err != nil {
		t.Fatalf("StartResponse: %v", err)
	}
	return r
}

func (e *env) link(t *testing.T, r forms.Response) formsvc.Link {
	return formsvc.Link{ID: newID(t), TenantID: e.tenant, SubjectID: "cust-1", RefID: r.ID, BirthDateChecked: true}
}

func TestAuthorizeAndCheckLink(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	v := e.published(t, def(forms.SignatureOneSigner, phiguard.P2))
	r := e.draft(t, v)
	if err := e.svc.AuthorizeLink(ctx, e.clin, "cust-1", r.ID); err != nil {
		t.Fatalf("clinician making a link: %v", err)
	}
	if err := e.svc.AuthorizeLink(ctx, e.front, "cust-1", ""); err != nil {
		t.Fatalf("front desk listing links: %v", err)
	}
	if err := e.svc.AuthorizeLink(ctx, e.front, "cust-1", r.ID); code(err) != phiguard.ErrForbidden {
		t.Fatalf("front desk linked a P2 response: %v", err)
	}
	for _, a := range []authz.Actor{e.tech, {}, {TenantID: e.tenant, UserID: newID(t), Role: authz.RoleAdmin, Disabled: true}} {
		if err := e.svc.AuthorizeLink(ctx, a, "cust-1", r.ID); code(err) != phiguard.ErrForbidden {
			t.Errorf("role %q: %v", a.Role, err)
		}
	}
	if err := e.svc.AuthorizeLink(ctx, e.clin, "cust-2", r.ID); code(err) != phiguard.ErrNotFound {
		t.Fatalf("link of another customer's response: %v", err)
	}
	e.cust.noWrite[e.clin.UserID] = true
	if err := e.svc.AuthorizeLink(ctx, e.clin, "cust-1", r.ID); code(err) != phiguard.ErrForbidden {
		t.Fatalf("owner's write refusal: %v", err)
	}
	delete(e.cust.noWrite, e.clin.UserID)

	if err := e.svc.CheckLinkRef(ctx, e.clin, "cust-1", r.ID); err != nil {
		t.Fatalf("draft one-signer ref: %v", err)
	}
	s := e.submitted(t, v)
	if err := e.svc.CheckLinkRef(ctx, e.clin, "cust-1", s.ID); err != nil {
		t.Fatalf("submitted ref: %v", err)
	}
	if err := e.svc.CheckLinkRef(ctx, e.clin, "cust-2", s.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("other subject: %v", err)
	}
	unsigned := e.published(t, def(forms.SignatureNone, 0))
	if err := e.svc.CheckLinkRef(ctx, e.clin, "cust-1", e.draft(t, unsigned).ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("form without a signature: %v", err)
	}
	if err := e.svc.Void(ctx, e.admin, s.ID, forms.VoidWithdrawn); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.CheckLinkRef(ctx, e.clin, "cust-1", s.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("voided ref: %v", err)
	}
	// Revoking a link to a voided response is still allowed.
	if err := e.svc.AuthorizeLink(ctx, e.clin, "cust-1", s.ID); err != nil {
		t.Fatalf("authorize on a voided response: %v", err)
	}
}

func TestSignOnLinkFillsAndSigns(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	v := e.published(t, def(forms.SignatureOneSigner, phiguard.P2))
	r := e.draft(t, v)
	l := e.link(t, r)
	p := &portalLink{}

	view, err := e.svc.LinkForm(ctx, l)
	if err != nil || !view.Fill || !view.Typed || view.ConsentText != forms.DefaultConsentText || len(view.Answers) != 0 {
		t.Fatalf("LinkForm: %v %+v", err, view.Fill)
	}
	mark := forms.Mark{Kind: forms.MarkTyped, TypedName: "SYNTH Avery Quill"}
	good := forms.Answers{"full_name": secret, "agree": "yes"}

	if _, err := e.svc.SignOnLink(ctx, l, formsvc.LinkSignInput{Answers: good, Mark: mark}, p.complete); code(err) != phiguard.ErrInvalid {
		t.Fatalf("no consent: %v", err)
	}
	drawn := forms.Mark{Kind: forms.MarkDrawn, Strokes: [][]forms.Point{{{1, 1}, {2, 2}}}}
	if _, err := e.svc.SignOnLink(ctx, l, formsvc.LinkSignInput{Answers: good, Mark: drawn, Consent: true}, p.complete); code(err) != phiguard.ErrInvalid {
		t.Fatalf("drawn on the portal: %v", err)
	}
	_, err = e.svc.SignOnLink(ctx, l, formsvc.LinkSignInput{Answers: forms.Answers{"agree": "yes"}, Mark: mark, Consent: true}, p.complete)
	var ap *formsvc.AnswerProblem
	if !errors.As(err, &ap) || ap.Key != "full_name" || ap.Problem != forms.ProblemRequired {
		t.Fatalf("missing answer: %v", err)
	}
	if p.calls != 0 {
		t.Fatal("Complete ran for a refused signing")
	}

	sig, err := e.svc.SignOnLink(ctx, l, formsvc.LinkSignInput{Answers: good, Mark: mark, Consent: true}, p.complete)
	if err != nil {
		t.Fatalf("SignOnLink: %v", err)
	}
	if sig.SignerKind != forms.SignerPortal || sig.SignerUserID != "" || sig.PortalLinkID != l.ID ||
		sig.IdentityCheck != forms.IdentityPortalLinkBirthDate || len(sig.DocumentSHA256) != 64 || sig.PDFDocumentID != "" {
		t.Fatalf("signature %+v", sig)
	}
	if !p.used || p.calls != 1 {
		t.Fatal("link not completed once")
	}
	f, err := e.svc.Get(ctx, e.clin, r.ID)
	if err != nil || f.Response.Status != forms.StatusSigned || f.Response.SubmittedAt == nil || f.Answers["full_name"] != secret ||
		f.Signature == nil || f.Signature.PortalLinkID != l.ID || f.Mark.TypedName != "SYNTH Avery Quill" {
		t.Fatalf("Get after portal signing: %v", err)
	}
	if c, err := e.svc.Verify(ctx, e.clin, r.ID); err != nil || !c.Match || c.PDF != nil {
		t.Fatalf("Verify: %v %+v", err, c)
	}

	// The link is used: a second signing is refused and nothing changes.
	if _, err := e.svc.SignOnLink(ctx, l, formsvc.LinkSignInput{Answers: good, Mark: mark, Consent: true}, p.complete); code(err) != phiguard.ErrInvalid {
		t.Fatalf("second signing on a signed response: %v", err)
	}
	if _, err := e.svc.LinkForm(ctx, l); code(err) != phiguard.ErrInvalid {
		t.Fatalf("LinkForm of a signed response: %v", err)
	}

	// Staff make the PDF afterwards, once.
	sig2, err := e.svc.MakePDF(ctx, e.clin, r.ID)
	if err != nil || sig2.PDFDocumentID == "" || len(e.files.docs) != 1 {
		t.Fatalf("MakePDF: %v", err)
	}
	if _, err := e.svc.MakePDF(ctx, e.clin, r.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("second MakePDF: %v", err)
	}
	if c, err := e.svc.Verify(ctx, e.clin, r.ID); err != nil || !c.Match || c.PDF == nil || !*c.PDF {
		t.Fatalf("Verify with PDF: %v", err)
	}
	if _, err := e.svc.MakePDF(ctx, e.front, r.ID); code(err) != phiguard.ErrForbidden {
		t.Fatalf("front desk MakePDF on P2: %v", err)
	}

	// The chain and the store's outbox: link events carry the purpose and
	// the link id, no user, and never an answer or the name. The signing's
	// event is saved with the write.
	evs := append(chainEvents(t, e), e.store.Events...)
	var views, signs int
	for _, ev := range evs {
		if strings.Contains(ev.Action+ev.ObjectType+ev.ObjectID, secret) || strings.Contains(ev.Action+ev.ObjectID, "Avery") {
			t.Fatal("value in the chain")
		}
		if ev.ObjectType == formsvc.LinkPurpose {
			if ev.ObjectID != l.ID || ev.ActorUserID != "" {
				t.Fatalf("link event %+v", ev)
			}
			switch ev.Action {
			case "forms.sign.view":
				views++
			case "forms.sign.sign":
				if ev.Outcome == "allowed" {
					signs++
				}
			}
		}
	}
	if signs != 1 || views < 1 {
		t.Fatalf("link events: %d views, %d signs", views, signs)
	}
}

func TestSignOnLinkSubmittedAndRefusals(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	v := e.published(t, def(forms.SignatureOneSigner, 0))
	r := e.submitted(t, v)
	l := e.link(t, r)
	l.BirthDateChecked = false
	mark := forms.Mark{Kind: forms.MarkTyped, TypedName: "SYNTH Avery Quill"}

	view, err := e.svc.LinkForm(ctx, l)
	if err != nil || view.Fill || view.Answers["full_name"] != secret {
		t.Fatalf("LinkForm of a submitted response: %v", err)
	}

	// A failing write or commit leaves the response as it was.
	broken := &portalLink{fail: errors.New("commit failed")}
	if _, err := e.svc.SignOnLink(ctx, l, formsvc.LinkSignInput{Mark: mark, Consent: true}, broken.complete); code(err) != phiguard.ErrInternal {
		t.Fatalf("failed commit: %v", err)
	}
	closed := &portalLink{used: true}
	if _, err := e.svc.SignOnLink(ctx, l, formsvc.LinkSignInput{Mark: mark, Consent: true}, closed.complete); !errors.Is(err, formsvc.ErrLinkClosed) {
		t.Fatalf("closed link: %v", err)
	}
	if f, _ := e.svc.Get(ctx, e.clin, r.ID); f.Response.Status != forms.StatusSubmitted || f.Signature != nil {
		t.Fatal("a refused signing changed the response")
	}

	// Answers given for a submitted response are ignored: the submitted ones are signed.
	p := &portalLink{}
	sig, err := e.svc.SignOnLink(ctx, l, formsvc.LinkSignInput{Answers: forms.Answers{"full_name": "SYNTH Other"}, Mark: mark, Consent: true}, p.complete)
	if err != nil || sig.IdentityCheck != forms.IdentityPortalLink {
		t.Fatalf("SignOnLink: %v", err)
	}
	if f, _ := e.svc.Get(ctx, e.clin, r.ID); f.Answers["full_name"] != secret {
		t.Fatal("submitted answers changed")
	}

	// Drawn only: the portal page cannot sign.
	if err := e.set.Set(ctx, e.tenant, forms.SettingSignatureKinds, forms.KindsDrawn, e.admin.UserID, e.now); err != nil {
		t.Fatal(err)
	}
	r2 := e.submitted(t, v)
	l2 := e.link(t, r2)
	if view, err := e.svc.LinkForm(ctx, l2); err != nil || view.Typed {
		t.Fatalf("drawn-only view: %v", err)
	}
	if _, err := e.svc.SignOnLink(ctx, l2, formsvc.LinkSignInput{Mark: mark, Consent: true}, (&portalLink{}).complete); code(err) != phiguard.ErrInvalid {
		t.Fatalf("typed under drawn only: %v", err)
	}
}

func TestLinksOffWithoutOwnerType(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	v := e.published(t, def(forms.SignatureOneSigner, 0))
	r := e.draft(t, v)
	svc, err := formsvc.New(formsvc.Config{Store: e.store, Owners: func(string) (formsvc.Owner, bool) { return e.cust.Owner(), true },
		Settings: e.set, Writer: audit.NewWriter(e.chain), FieldKey: e.key})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.AuthorizeLink(ctx, e.clin, "cust-1", r.ID); code(err) != phiguard.ErrForbidden {
		t.Fatalf("links without an owner type: %v", err)
	}
	if _, err := svc.LinkForm(ctx, e.link(t, r)); code(err) != phiguard.ErrNotFound {
		t.Fatalf("LinkForm without an owner type: %v", err)
	}
}
