package formsvc_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/forms"
	"newmill-platform/internal/modules/forms/formspdf"
	"newmill-platform/internal/modules/forms/formsvc"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
)

const secret = "SYNTH-Avery-Quill-SECRET"

func newID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// owner is a fake owner module: records it holds, and actors it refuses.
type owner struct {
	class    phiguard.Class
	records  map[string]bool
	noRead   map[string]bool // user ids
	noWrite  map[string]bool
	writeErr error
}

func (o *owner) Owner() formsvc.Owner {
	return formsvc.Owner{Class: o.class,
		Exists: func(ctx context.Context, tenantID, id string) error {
			if !o.records[id] {
				return errors.New("no record")
			}
			return nil
		},
		MayRead: func(ctx context.Context, a authz.Actor, id string) error {
			if o.noRead[a.UserID] {
				return errors.New("no")
			}
			return nil
		},
		MayWrite: func(ctx context.Context, a authz.Actor, id string) error {
			if o.noWrite[a.UserID] {
				return errors.New("no")
			}
			return nil
		}}
}

// files is a fake documents module.
type files struct {
	docs    map[string][]byte
	fail    bool
	corrupt bool
}

func (f *files) Put(ctx context.Context, a authz.Actor, ownerType, ownerID, title string, pdf []byte) (string, error) {
	if f.fail {
		return "", errors.New("documents refused")
	}
	id, _ := ids.NewUUID()
	f.docs[id] = append([]byte(nil), pdf...)
	return id, nil
}

func (f *files) SHA256(ctx context.Context, a authz.Actor, id string) (string, error) {
	b, ok := f.docs[id]
	if !ok {
		return "", errors.New("missing")
	}
	if f.corrupt {
		b = append(b, 'x')
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

type env struct {
	svc      *formsvc.Service
	store    *formsvc.MemoryStore
	chain    *audit.MemoryStore
	set      *settings.Settings
	files    *files
	cust     *owner
	key      []byte
	tenant   string
	admin    authz.Actor
	adminNo2 authz.Actor
	clin     authz.Actor
	front    authz.Actor
	tech     authz.Actor
	now      time.Time
	kicks    int
}

func setup(t *testing.T) *env {
	t.Helper()
	e := &env{tenant: newID(t), store: formsvc.NewMemoryStore(), chain: audit.NewMemoryStore(),
		files: &files{docs: map[string][]byte{}}, now: time.Date(2026, 11, 23, 2, 0, 0, 123456789, time.UTC)}
	reg := settings.NewRegistry()
	if err := reg.Register(forms.Settings()...); err != nil {
		t.Fatal(err)
	}
	e.set = &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
	e.key = make([]byte, 32)
	if _, err := rand.Read(e.key); err != nil {
		t.Fatal(err)
	}
	e.cust = &owner{records: map[string]bool{"cust-1": true, "cust-2": true}, noRead: map[string]bool{}, noWrite: map[string]bool{}}
	owners := func(typ string) (formsvc.Owner, bool) {
		if typ == "customer" {
			return e.cust.Owner(), true
		}
		return formsvc.Owner{}, false
	}
	svc, err := formsvc.New(formsvc.Config{Store: e.store, Owners: owners, Files: e.files, Render: formspdf.Render,
		Settings: e.set, Writer: audit.NewWriter(e.chain), FieldKey: e.key, Source: "test", Synthetic: true,
		Clock: func() time.Time { e.now = e.now.Add(time.Second); return e.now },
		Kick:  func(string) { e.kicks++ }, LinkOwnerType: "customer"})
	if err != nil {
		t.Fatal(err)
	}
	e.svc = svc
	mk := func(r authz.Role, mfa bool) authz.Actor {
		return authz.Actor{TenantID: e.tenant, UserID: newID(t), Role: r, MFAVerified: mfa}
	}
	e.admin, e.adminNo2 = mk(authz.RoleAdmin, true), mk(authz.RoleAdmin, false)
	e.clin, e.front, e.tech = mk(authz.RoleClinician, true), mk(authz.RoleFrontDesk, true), mk(authz.RoleMaintenanceTech, true)
	return e
}

func def(sig string, class phiguard.Class) forms.Definition {
	d := forms.Definition{Fields: []forms.Field{
		{Key: "intro", Label: "Intro", Kind: forms.KindInfo, Text: "SYNTH consent form."},
		{Key: "full_name", Label: "Full name", Kind: forms.KindText, Required: true, Class: class},
		{Key: "agree", Label: "Agree?", Kind: forms.KindYesNo, Required: true},
	}, Signature: sig}
	if sig == forms.SignatureOneSigner {
		d.Statement = "SYNTH I agree to the above."
	}
	return d
}

// published makes a template with one published version.
func (e *env) published(t *testing.T, d forms.Definition) forms.Version {
	t.Helper()
	ctx := context.Background()
	tp, err := e.svc.CreateTemplate(ctx, e.admin, "SYNTH Consent")
	if err != nil {
		t.Fatalf("CreateTemplate: %v", err)
	}
	if _, err := e.svc.SaveDraft(ctx, e.admin, tp.ID, d); err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}
	v, err := e.svc.Publish(ctx, e.admin, tp.ID)
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	return v
}

// submitted makes a submitted response for cust-1.
func (e *env) submitted(t *testing.T, v forms.Version) forms.Response {
	t.Helper()
	ctx := context.Background()
	r, err := e.svc.StartResponse(ctx, e.clin, formsvc.StartInput{VersionID: v.ID, OwnerType: "customer", OwnerID: "cust-1"})
	if err != nil {
		t.Fatalf("StartResponse: %v", err)
	}
	if err := e.svc.SaveAnswers(ctx, e.clin, r.ID, forms.Answers{"full_name": secret, "agree": "yes"}); err != nil {
		t.Fatalf("SaveAnswers: %v", err)
	}
	if err := e.svc.Submit(ctx, e.clin, r.ID); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	return r
}

func code(err error) phiguard.Code {
	if err == nil {
		return ""
	}
	return phiguard.ClientOf(err).Code
}

func TestTemplateLifecycle(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	for _, a := range []authz.Actor{e.adminNo2, e.clin, e.front, e.tech, {}} {
		if _, err := e.svc.CreateTemplate(ctx, a, "SYNTH x"); code(err) != phiguard.ErrForbidden {
			t.Errorf("role %q created a template: %v", a.Role, err)
		}
	}
	tp, err := e.svc.CreateTemplate(ctx, e.admin, "  SYNTH Consent ")
	if err != nil || tp.Name != "SYNTH Consent" {
		t.Fatalf("CreateTemplate: %v", err)
	}
	if _, err := e.svc.Publish(ctx, e.admin, tp.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("publish with no draft: %v", err)
	}
	bad := def(forms.SignatureOneSigner, 0)
	bad.Statement = ""
	if _, err := e.svc.SaveDraft(ctx, e.admin, tp.ID, bad); code(err) != phiguard.ErrInvalid {
		t.Fatalf("bad draft: %v", err)
	}
	if _, err := e.svc.SaveDraft(ctx, e.admin, tp.ID, def(forms.SignatureOneSigner, 0)); err != nil {
		t.Fatal(err)
	}
	v1, err := e.svc.Publish(ctx, e.admin, tp.ID)
	if err != nil || v1.Version != 1 || len(v1.DefinitionSHA256) != 64 {
		t.Fatalf("Publish: %v", err)
	}
	got, vs, err := e.svc.Template(ctx, e.front, tp.ID)
	if err != nil || got.Draft != nil || len(vs) != 1 {
		t.Fatalf("Template after publish: %v", err)
	}
	if _, err := e.svc.SaveDraft(ctx, e.admin, tp.ID, def(forms.SignatureNone, phiguard.P2)); err != nil {
		t.Fatal(err)
	}
	v2, err := e.svc.Publish(ctx, e.admin, tp.ID)
	if err != nil || v2.Version != 2 || v2.DefinitionSHA256 == v1.DefinitionSHA256 {
		t.Fatalf("second publish: %v", err)
	}
	// Version 1 never changed.
	again, err := e.svc.Version(ctx, e.clin, v1.ID)
	if err != nil || again.DefinitionSHA256 != v1.DefinitionSHA256 {
		t.Fatal("version 1 changed")
	}
	if err := e.svc.Retire(ctx, e.clin, tp.ID); code(err) != phiguard.ErrForbidden {
		t.Fatal("clinician retired")
	}
	if err := e.svc.Retire(ctx, e.admin, tp.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.StartResponse(ctx, e.clin, formsvc.StartInput{VersionID: v1.ID, OwnerType: "customer", OwnerID: "cust-1"}); code(err) != phiguard.ErrInvalid {
		t.Fatalf("response to a retired template: %v", err)
	}
	if _, err := e.svc.SaveDraft(ctx, e.admin, tp.ID, def(forms.SignatureNone, 0)); code(err) != phiguard.ErrInvalid {
		t.Fatalf("draft on a retired template: %v", err)
	}
}

func TestSignAndVerify(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	v := e.published(t, def(forms.SignatureOneSigner, 0))
	r := e.submitted(t, v)

	if err := e.svc.SaveAnswers(ctx, e.clin, r.ID, forms.Answers{"full_name": "x", "agree": "no"}); code(err) != phiguard.ErrInvalid {
		t.Fatalf("answers changed after submit: %v", err)
	}
	typed := forms.Mark{Kind: forms.MarkTyped, TypedName: secret}
	if _, err := e.svc.Sign(ctx, e.clin, r.ID, formsvc.SignInput{Mark: typed, SignerKind: forms.SignerInPerson}); code(err) != phiguard.ErrInvalid {
		t.Fatalf("signed without consent: %v", err)
	}
	if _, err := e.svc.Sign(ctx, e.clin, r.ID, formsvc.SignInput{Mark: typed, SignerKind: "portal", Consent: true}); code(err) != phiguard.ErrInvalid {
		t.Fatalf("unknown signer kind: %v", err)
	}
	if err := e.set.Set(ctx, e.tenant, forms.SettingSignatureKinds, forms.KindsDrawn, e.admin.UserID, e.now); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Sign(ctx, e.clin, r.ID, formsvc.SignInput{Mark: typed, SignerKind: forms.SignerInPerson, Consent: true}); code(err) != phiguard.ErrInvalid {
		t.Fatalf("typed signature when only drawn is allowed: %v", err)
	}
	if err := e.set.Set(ctx, e.tenant, forms.SettingConsentText, "SYNTH custom consent wording.", e.admin.UserID, e.now); err != nil {
		t.Fatal(err)
	}
	drawn := forms.Mark{Kind: forms.MarkDrawn, Strokes: [][]forms.Point{{{10, 500}, {300, 200}, {600, 800}, {990, 400}}, {{500, 500}}}}
	sig, err := e.svc.Sign(ctx, e.clin, r.ID, formsvc.SignInput{Mark: drawn, SignerKind: forms.SignerInPerson, Consent: true})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if sig.SignerUserID != e.clin.UserID || sig.IdentityCheck != forms.IdentityStaffSession || sig.ConsentText != "SYNTH custom consent wording." ||
		len(sig.DocumentSHA256) != 64 || sig.PDFDocumentID == "" || len(sig.PDFSHA256) != 64 {
		t.Fatalf("signature %+v", sig)
	}
	if sig.SignedAt.Nanosecond()%1000 != 0 {
		t.Fatal("signed_at is not whole microseconds")
	}
	pdf := e.files.docs[sig.PDFDocumentID]
	if !strings.HasPrefix(string(pdf), "%PDF-1.4") || !strings.Contains(string(pdf), sig.DocumentSHA256) {
		t.Fatal("stored PDF is not the signed copy")
	}
	if _, err := e.svc.Sign(ctx, e.clin, r.ID, formsvc.SignInput{Mark: drawn, SignerKind: forms.SignerStaff, Consent: true}); code(err) != phiguard.ErrInvalid {
		t.Fatalf("signed twice: %v", err)
	}

	f, err := e.svc.Get(ctx, e.clin, r.ID)
	if err != nil || f.Response.Status != forms.StatusSigned || f.Answers["full_name"] != secret || f.Mark == nil || f.Mark.Kind != forms.MarkDrawn {
		t.Fatalf("Get: %v", err)
	}
	c, err := e.svc.Verify(ctx, e.admin, r.ID)
	if err != nil || !c.Match || c.PDF == nil || !*c.PDF {
		t.Fatalf("Verify: %+v %v", c, err)
	}

	// A changed copy of the PDF is caught.
	e.files.corrupt = true
	if c, _ := e.svc.Verify(ctx, e.admin, r.ID); !c.Match || *c.PDF {
		t.Fatal("changed PDF not caught")
	}
	e.files.corrupt = false

	// Answers changed behind the service's back are caught.
	tb, _ := forms.Answers{"full_name": "SYNTH someone else", "agree": "yes"}.Canonical()
	sealed, err := fieldcrypt.Seal(e.key, tb, forms.AnswersAAD(e.tenant, r.ID))
	if err != nil {
		t.Fatal(err)
	}
	e.store.TamperAnswers(r.ID, sealed)
	if c, err := e.svc.Verify(ctx, e.admin, r.ID); err != nil || c.Match {
		t.Fatalf("changed answers not caught: %v", err)
	}

	// No answer, name or stroke reached the audit records, and the checks
	// were recorded with their outcome.
	all := append(append([]audit.Event{}, e.store.Events...), chainEvents(t, e)...)
	outcomes := map[string]int{}
	for _, ev := range all {
		s := fmt.Sprintf("%v", ev)
		if strings.Contains(s, secret) || strings.Contains(s, "SYNTH custom") {
			t.Fatalf("audit event carries content: %s", ev.Action)
		}
		if ev.Action == formsvc.ObjectResponse+formsvc.ActVerify {
			outcomes[ev.Outcome]++
		}
	}
	if outcomes[formsvc.OutcomeMatch] != 1 || outcomes[formsvc.OutcomeMismatch] != 2 {
		t.Fatalf("verify outcomes %v", outcomes)
	}
	// create, draft, publish, start, answers, submit, sign, pdf.
	if e.kicks != 8 {
		t.Fatalf("audit relay kicked %d times, want 8", e.kicks)
	}
	if !hasAction(all, formsvc.ObjectResponse+formsvc.ActSign) || !hasAction(all, formsvc.ObjectResponse+formsvc.ActPDF) ||
		!hasAction(all, formsvc.ObjectResponse+formsvc.ActView) {
		t.Fatal("sign, pdf or view not audited")
	}
}

func chainEvents(t *testing.T, e *env) []audit.Event {
	t.Helper()
	evs, err := e.chain.All(context.Background(), e.tenant)
	if err != nil {
		t.Fatal(err)
	}
	if ok, bad := audit.Verify(evs); !ok {
		t.Fatalf("audit chain broken at %d", bad)
	}
	return evs
}

func hasAction(evs []audit.Event, action string) bool {
	for _, ev := range evs {
		if ev.Action == action {
			return true
		}
	}
	return false
}

func TestSignTypedWithoutFiles(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	v := e.published(t, def(forms.SignatureOneSigner, 0))
	r := e.submitted(t, v)
	e.files.fail = true
	sig, err := e.svc.Sign(ctx, e.clin, r.ID, formsvc.SignInput{Mark: forms.Mark{Kind: forms.MarkTyped, TypedName: secret},
		SignerKind: forms.SignerStaff, Consent: true})
	if err != nil {
		t.Fatalf("Sign must stand when the PDF cannot be stored: %v", err)
	}
	if sig.PDFDocumentID != "" || sig.ConsentText != forms.DefaultConsentText {
		t.Fatal("signature claims a PDF")
	}
	c, err := e.svc.Verify(ctx, e.clin, r.ID)
	if err != nil || !c.Match || c.PDF != nil {
		t.Fatalf("Verify without a PDF: %+v %v", c, err)
	}
	failed := false
	for _, ev := range chainEvents(t, e) {
		if ev.Action == formsvc.ObjectResponse+formsvc.ActPDF && ev.Outcome == formsvc.OutcomeError {
			failed = true
		}
	}
	if !failed {
		t.Fatal("failed PDF not audited")
	}
}

func TestUnsignedTemplateAndAnswers(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	v := e.published(t, def(forms.SignatureNone, 0))
	r, err := e.svc.StartResponse(ctx, e.front, formsvc.StartInput{VersionID: v.ID, OwnerType: "customer", OwnerID: "cust-2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SaveAnswers(ctx, e.front, r.ID, forms.Answers{"agree": "yes"}); err != nil {
		t.Fatalf("partial draft: %v", err)
	}
	err = e.svc.Submit(ctx, e.front, r.ID)
	var ap *formsvc.AnswerProblem
	if !errors.As(err, &ap) || ap.Key != "full_name" || ap.Problem != forms.ProblemRequired || code(err) != phiguard.ErrInvalid {
		t.Fatalf("submit with a missing answer: %v", err)
	}
	if err := e.svc.SaveAnswers(ctx, e.front, r.ID, forms.Answers{"agree": "perhaps"}); !errors.As(err, &ap) || ap.Problem != forms.ProblemBadYesNo {
		t.Fatalf("bad answer: %v", err)
	}
	if err := e.svc.SaveAnswers(ctx, e.front, r.ID, forms.Answers{"agree": "yes", "full_name": "SYNTH B"}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Submit(ctx, e.front, r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Sign(ctx, e.front, r.ID, formsvc.SignInput{Mark: forms.Mark{Kind: forms.MarkTyped, TypedName: "SYNTH B"},
		SignerKind: forms.SignerStaff, Consent: true}); code(err) != phiguard.ErrInvalid {
		t.Fatalf("signed a form that asks for no signature: %v", err)
	}
	if _, err := e.svc.Verify(ctx, e.front, r.ID); code(err) != phiguard.ErrInvalid {
		t.Fatalf("verify an unsigned response: %v", err)
	}
}

func TestAccess(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	p1 := e.published(t, def(forms.SignatureOneSigner, 0))
	p2 := e.published(t, def(forms.SignatureOneSigner, phiguard.P2))
	start := func(a authz.Actor, v forms.Version, typ, id string) error {
		_, err := e.svc.StartResponse(ctx, a, formsvc.StartInput{VersionID: v.ID, OwnerType: typ, OwnerID: id})
		return err
	}
	if err := start(e.clin, p1, "lease", "cust-1"); code(err) != phiguard.ErrNotFound {
		t.Fatalf("unknown owner type: %v", err)
	}
	if err := start(e.clin, p1, "customer", "cust-9"); code(err) != phiguard.ErrNotFound {
		t.Fatalf("missing record: %v", err)
	}
	if err := start(e.clin, p1, "customer", "bad id"); code(err) != phiguard.ErrNotFound {
		t.Fatalf("malformed owner id: %v", err)
	}
	e.cust.noWrite[e.clin.UserID] = true
	if err := start(e.clin, p1, "customer", "cust-1"); code(err) != phiguard.ErrForbidden {
		t.Fatalf("owner refused write: %v", err)
	}
	delete(e.cust.noWrite, e.clin.UserID)
	if err := start(e.front, p2, "customer", "cust-1"); code(err) != phiguard.ErrForbidden {
		t.Fatalf("front desk started a P2 response: %v", err)
	}
	if err := start(e.tech, p1, "customer", "cust-1"); code(err) != phiguard.ErrForbidden {
		t.Fatalf("property role started a response: %v", err)
	}
	other := e.clin
	other.TenantID = newID(t)
	r1 := e.submitted(t, p1)
	r2 := e.submitted(t, p2)
	if _, err := e.svc.Get(ctx, other, r1.ID); code(err) != phiguard.ErrNotFound {
		t.Fatalf("another tenant read a response: %v", err)
	}
	if _, err := e.svc.Get(ctx, e.front, r2.ID); code(err) != phiguard.ErrForbidden {
		t.Fatalf("front desk read a P2 response: %v", err)
	}
	list, err := e.svc.List(ctx, e.front, "customer", "cust-1")
	if err != nil || len(list) != 1 || list[0].ID != r1.ID {
		t.Fatalf("front desk list: %d %v", len(list), err)
	}
	list, err = e.svc.List(ctx, e.clin, "customer", "cust-1")
	if err != nil || len(list) != 2 || list[0].ID != r2.ID {
		t.Fatalf("clinician list: %d %v", len(list), err)
	}
	e.cust.noRead[e.clin.UserID] = true
	if _, err := e.svc.Get(ctx, e.clin, r1.ID); code(err) != phiguard.ErrForbidden {
		t.Fatalf("owner refused read: %v", err)
	}
	if _, err := e.svc.List(ctx, e.clin, "customer", "cust-1"); code(err) != phiguard.ErrForbidden {
		t.Fatalf("owner refused list: %v", err)
	}
	refused := 0
	for _, ev := range chainEvents(t, e) {
		if ev.Action == formsvc.ObjectResponse+formsvc.ActRefused {
			refused++
		}
	}
	if refused < 5 {
		t.Fatalf("refusals audited: %d", refused)
	}
}

func TestAmendAndVoid(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	v := e.published(t, def(forms.SignatureOneSigner, 0))
	r := e.submitted(t, v)
	draft, err := e.svc.StartResponse(ctx, e.clin, formsvc.StartInput{VersionID: v.ID, OwnerType: "customer", OwnerID: "cust-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.StartResponse(ctx, e.clin, formsvc.StartInput{VersionID: v.ID, OwnerType: "customer", OwnerID: "cust-1", Amends: draft.ID}); code(err) != phiguard.ErrInvalid {
		t.Fatalf("amended a draft: %v", err)
	}
	if _, err := e.svc.StartResponse(ctx, e.clin, formsvc.StartInput{VersionID: v.ID, OwnerType: "customer", OwnerID: "cust-2", Amends: r.ID}); code(err) != phiguard.ErrInvalid {
		t.Fatalf("amended another owner's response: %v", err)
	}
	am, err := e.svc.StartResponse(ctx, e.clin, formsvc.StartInput{VersionID: v.ID, OwnerType: "customer", OwnerID: "cust-1", Amends: r.ID})
	if err != nil {
		t.Fatal(err)
	}
	f, err := e.svc.Get(ctx, e.clin, r.ID)
	if err != nil || f.Response.AmendedBy != am.ID {
		t.Fatalf("amended by: %v", err)
	}
	if err := e.svc.Void(ctx, e.clin, r.ID, forms.VoidWithdrawn); code(err) != phiguard.ErrForbidden {
		t.Fatalf("clinician voided: %v", err)
	}
	if err := e.svc.Void(ctx, e.admin, r.ID, "because"); code(err) != phiguard.ErrInvalid {
		t.Fatalf("free-text reason: %v", err)
	}
	if err := e.svc.Void(ctx, e.admin, r.ID, forms.VoidEnteredInError); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Void(ctx, e.admin, r.ID, forms.VoidEnteredInError); code(err) != phiguard.ErrInvalid {
		t.Fatalf("voided twice: %v", err)
	}
	f, _ = e.svc.Get(ctx, e.admin, r.ID)
	if f.Response.Status != forms.StatusVoided || f.Response.VoidedBy != e.admin.UserID || f.Response.VoidReason != forms.VoidEnteredInError {
		t.Fatal("void not recorded")
	}
	if _, err := e.svc.Sign(ctx, e.clin, r.ID, formsvc.SignInput{Mark: forms.Mark{Kind: forms.MarkTyped, TypedName: "SYNTH"},
		SignerKind: forms.SignerStaff, Consent: true}); code(err) != phiguard.ErrInvalid {
		t.Fatalf("signed a void response: %v", err)
	}
}

func TestNewRefusesBadConfig(t *testing.T) {
	if _, err := formsvc.New(formsvc.Config{}); err == nil {
		t.Fatal("empty config accepted")
	}
	e := setup(t)
	_, err := formsvc.New(formsvc.Config{Store: e.store, Owners: func(string) (formsvc.Owner, bool) { return formsvc.Owner{}, false },
		Settings: e.set, Writer: audit.NewWriter(e.chain), FieldKey: e.key, Files: e.files})
	if err == nil {
		t.Fatal("files without a renderer accepted")
	}
}
