package serverwire

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/documents"
	"newmill-platform/internal/modules/forms"
	"newmill-platform/internal/modules/forms/formspdf"
	"newmill-platform/internal/modules/forms/formsvc"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalfixtures"
	"newmill-platform/internal/modules/portal/portalpages"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/uploads"
)

// TestFormsModuleWiring: forms needs documents, comes after documents and
// the portal in the full build, and fails cleanly without documents.
func TestFormsModuleWiring(t *testing.T) {
	m := FormsModule()
	if m.Name != "forms" || len(m.Requires) != 1 || m.Requires[0] != "documents" || m.Migrations == nil || m.Settings == nil || m.Data == nil {
		t.Fatal("forms module shape")
	}
	if err := m.Data(&module.Context{Deps: &server.Deps{}}); err == nil {
		t.Fatal("forms wired without documents")
	}
	at := map[string]int{}
	for i, x := range All() {
		at[x.Name] = i + 1
	}
	if at["forms"] == 0 || at["forms"] < at["documents"] || at["forms"] < at["portal"] {
		t.Fatalf("forms must come after documents and the portal in All: %v", at)
	}
}

// TestFormsSignThroughPortal signs a synthetic response end to end through
// the portal's own link pages: the purpose registers, staff make a link
// through the portal, the person gives the date of birth, fills in and
// signs, and the link is then used.
func TestFormsSignThroughPortal(t *testing.T) {
	ctx := context.Background()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	reg := settings.NewRegistry()
	if err := reg.Register(portal.Settings()...); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(forms.Settings()...); err != nil {
		t.Fatal(err)
	}
	set := &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
	tenant, client := portalfixtures.NewID(), portalfixtures.NewID()
	if err := set.Set(ctx, tenant, portal.SettingEnabled, "true", portalfixtures.NewID(), time.Now()); err != nil {
		t.Fatal(err)
	}
	birth := time.Date(1990, 4, 12, 0, 0, 0, 0, time.UTC)
	chain := audit.NewMemoryStore()

	allow := func(ctx context.Context, a authz.Actor, id string) error { return nil }
	owners := func(typ string) (formsvc.Owner, bool) {
		return formsvc.Owner{Exists: func(ctx context.Context, tenantID, id string) error { return nil }, MayRead: allow, MayWrite: allow},
			typ == formsLinkOwnerType
	}
	fstore := formsvc.NewMemoryStore()
	svc, err := formsvc.New(formsvc.Config{Store: fstore, Owners: owners, Settings: set, Writer: audit.NewWriter(chain),
		FieldKey: key, Source: "test", Synthetic: true, LinkOwnerType: formsLinkOwnerType})
	if err != nil {
		t.Fatal(err)
	}
	purposes := portal.NewPurposes()
	p, err := formsSignPurpose(svc)
	if err != nil {
		t.Fatal(err)
	}
	if err := purposes.Register(p); err != nil {
		t.Fatalf("register forms.sign: %v", err)
	}
	pstore, err := portal.NewMemoryStore(key)
	if err != nil {
		t.Fatal(err)
	}
	psvc, err := portal.NewService(portal.Config{Store: pstore, BirthDates: portalfixtures.BirthDates{client: birth},
		Gate: portal.RoleGate{}, Writer: audit.NewWriter(chain), Settings: set, Purposes: purposes})
	if err != nil {
		t.Fatal(err)
	}
	purposes.Freeze()
	links := portalpages.NewLinks(psvc, purposes, nil)

	admin := authz.Actor{TenantID: tenant, UserID: portalfixtures.NewID(), Role: authz.RoleAdmin, MFAVerified: true}
	tp, err := svc.CreateTemplate(ctx, admin, "SYNTH Consent")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveDraft(ctx, admin, tp.ID, forms.Definition{Fields: []forms.Field{
		{Key: "full_name", Label: "Full name", Kind: forms.KindText, Required: true},
	}, Signature: forms.SignatureOneSigner, Statement: "SYNTH I agree."}); err != nil {
		t.Fatal(err)
	}
	v, err := svc.Publish(ctx, admin, tp.ID)
	if err != nil {
		t.Fatal(err)
	}
	r, err := svc.StartResponse(ctx, admin, formsvc.StartInput{VersionID: v.ID, OwnerType: formsLinkOwnerType, OwnerID: client})
	if err != nil {
		t.Fatal(err)
	}

	// Staff make the link through the portal; a refusal comes back as the
	// portal's own error.
	if _, _, err := psvc.MakeLinkFor(ctx, admin, p, portalfixtures.NewID(), r.ID, 0); err != portal.ErrMissing && err != portal.ErrBadRequest {
		t.Fatalf("link for another person's response: %v", err)
	}
	tech := authz.Actor{TenantID: tenant, UserID: portalfixtures.NewID(), Role: authz.RoleMaintenanceTech, MFAVerified: true}
	if _, _, err := psvc.MakeLinkFor(ctx, tech, p, client, r.ID, 0); err != portal.ErrForbidden {
		t.Fatalf("link by a role forms refuses: %v", err)
	}
	token, l, err := psvc.MakeLinkFor(ctx, admin, p, client, r.ID, 0)
	if err != nil {
		t.Fatalf("MakeLinkFor: %v", err)
	}
	path := portalpages.LinkPrefix + portal.LinkRef(tenant, token)

	cookies := map[string]*http.Cookie{}
	do := func(method string, form url.Values) *httptest.ResponseRecorder {
		var req *http.Request
		if form != nil {
			req = httptest.NewRequest(method, "https://portal.test"+path, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		} else {
			req = httptest.NewRequest(method, "https://portal.test"+path, nil)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		links.ServeHTTP(w, req)
		for _, c := range w.Result().Cookies() {
			cookies[c.Name] = c
		}
		return w
	}
	csrf := func() string { return cookies["portal_csrf"].Value }

	if w := do(http.MethodGet, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `name="birth_date"`) {
		t.Fatalf("first GET is not the date-of-birth step: %d", w.Code)
	}
	if w := do(http.MethodPost, url.Values{"csrf": {csrf()}, "step": {"birth"}, "birth_date": {"1990-04-12"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("birth date: %d", w.Code)
	}
	w := do(http.MethodGet, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `name="f_full_name"`) || !strings.Contains(w.Body.String(), "SYNTH I agree.") {
		t.Fatalf("signing page: %d", w.Code)
	}
	w = do(http.MethodPost, url.Values{"csrf": {csrf()}, "step": {"sign"}, "f_full_name": {"SYNTH Avery"},
		"consent": {"yes"}, "typed_name": {"SYNTH Avery"}})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Thank you") {
		t.Fatalf("sign: %d %s", w.Code, w.Body.String())
	}
	f, err := svc.Get(ctx, admin, r.ID)
	if err != nil || f.Response.Status != forms.StatusSigned || f.Signature == nil || f.Signature.PortalLinkID != l.ID ||
		f.Signature.IdentityCheck != forms.IdentityPortalLinkBirthDate || f.Answers["full_name"] != "SYNTH Avery" {
		t.Fatalf("response after portal signing: %v", err)
	}
	if c, err := svc.Verify(ctx, admin, r.ID); err != nil || !c.Match {
		t.Fatalf("Verify: %v", err)
	}
	// The link is used: it opens nothing now.
	if w := do(http.MethodGet, nil); w.Code == http.StatusOK && strings.Contains(w.Body.String(), `name="typed_name"`) {
		t.Fatal("a used link still shows the signing page")
	}
	evs, err := chain.All(ctx, tenant)
	if err != nil {
		t.Fatal(err)
	}
	var used bool
	for _, ev := range evs {
		if ev.Action == "portal_link.used" && ev.ObjectID == l.ID && ev.Outcome == "allowed" {
			used = true
		}
		if strings.Contains(ev.ObjectID+ev.Action, "Avery") {
			t.Fatal("a value reached the chain")
		}
	}
	if !used {
		t.Fatal("the portal did not record the link as used")
	}
}

// TestFormsSignedPDFThroughDocuments signs a synthetic response with the
// real documents service behind the forms adapter: before documents has
// the upload path the signature is recorded without a PDF; once the Jobs
// hook hands it over, staff make the PDF, it is filed on the customer and
// its stored hash checks out.
func TestFormsSignedPDFThroughDocuments(t *testing.T) {
	ctx := context.Background()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	chain := audit.NewMemoryStore()
	docs, err := documents.New(documents.Deps{Store: documents.NewMemoryStore(), Writer: audit.NewWriter(chain),
		Owners: documents.NewRegistry()})
	if err != nil {
		t.Fatal(err)
	}
	allow := func(ctx context.Context, a authz.Actor, id string) error { return nil }
	if err := docs.Owners().AddOwner(documents.Owner{Type: formsLinkOwnerType, Module: "customers", Class: phiguard.P1, MayRead: allow, MayWrite: allow,
		Exists: func(ctx context.Context, tenantID, id string) error { return nil }}); err != nil {
		t.Fatal(err)
	}
	reg := settings.NewRegistry()
	if err := reg.Register(forms.Settings()...); err != nil {
		t.Fatal(err)
	}
	owners := func(typ string) (formsvc.Owner, bool) {
		o, ok := docs.Owners().Owner(typ)
		return formsvc.Owner{Class: o.Class, Exists: o.Exists, MayRead: o.MayRead, MayWrite: o.MayWrite}, ok
	}
	svc, err := formsvc.New(formsvc.Config{Store: formsvc.NewMemoryStore(), Owners: owners, Files: formsFiles(docs), Render: formspdf.Render,
		Settings: &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}, Writer: audit.NewWriter(chain),
		FieldKey: key, Source: "test", Synthetic: true, LinkOwnerType: formsLinkOwnerType})
	if err != nil {
		t.Fatal(err)
	}
	tenant, customer := portalfixtures.NewID(), portalfixtures.NewID()
	admin := authz.Actor{TenantID: tenant, UserID: portalfixtures.NewID(), Role: authz.RoleAdmin, MFAVerified: true}
	tp, err := svc.CreateTemplate(ctx, admin, "SYNTH Consent")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveDraft(ctx, admin, tp.ID, forms.Definition{Fields: []forms.Field{
		{Key: "full_name", Label: "Full name", Kind: forms.KindText, Required: true},
	}, Signature: forms.SignatureOneSigner, Statement: "SYNTH I agree."}); err != nil {
		t.Fatal(err)
	}
	v, err := svc.Publish(ctx, admin, tp.ID)
	if err != nil {
		t.Fatal(err)
	}
	r, err := svc.StartResponse(ctx, admin, formsvc.StartInput{VersionID: v.ID, OwnerType: formsLinkOwnerType, OwnerID: customer})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SaveAnswers(ctx, admin, r.ID, forms.Answers{"full_name": "SYNTH Avery Quill"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Submit(ctx, admin, r.ID); err != nil {
		t.Fatal(err)
	}
	sig, err := svc.Sign(ctx, admin, r.ID, formsvc.SignInput{Mark: forms.Mark{Kind: forms.MarkTyped, TypedName: "SYNTH Avery Quill"},
		SignerKind: forms.SignerStaff, Consent: true})
	if err != nil {
		t.Fatalf("sign before the upload path: %v", err)
	}
	if sig.PDFDocumentID != "" || len(sig.DocumentSHA256) != 64 {
		t.Fatalf("signature before the upload path: pdf %q, hash %q", sig.PDFDocumentID, sig.DocumentSHA256)
	}

	// The documents Jobs hook hands over the upload path.
	blobs, err := uploads.NewBlobs(t.TempDir(), key)
	if err != nil {
		t.Fatal(err)
	}
	files, err := uploads.New(uploads.NewMemoryStore(), blobs, audit.NewWriter(chain), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if err := files.Register(docs.UploadKindDef()); err != nil {
		t.Fatal(err)
	}
	docs.SetFiles(files)
	sig, err = svc.MakePDF(ctx, admin, r.ID)
	if err != nil || sig.PDFDocumentID == "" {
		t.Fatalf("MakePDF: %+v %v", sig, err)
	}
	d, err := docs.Get(ctx, admin, sig.PDFDocumentID)
	if err != nil || d.OwnerType != formsLinkOwnerType || d.OwnerID != customer || d.ContentType != "application/pdf" || d.Status() != documents.Ready {
		t.Fatalf("stored PDF %+v %v", d, err)
	}
	c, err := svc.Verify(ctx, admin, r.ID)
	if err != nil || !c.Match || c.PDF == nil || !*c.PDF {
		t.Fatalf("verify %+v %v", c, err)
	}
	// An owner type nobody registered is refused.
	if _, err := svc.StartResponse(ctx, admin, formsvc.StartInput{VersionID: v.ID, OwnerType: "lease", OwnerID: customer}); err == nil {
		t.Fatal("started on an unregistered owner type")
	}
}

// TestFormsHooksWithDocuments runs the real hooks in build order: documents'
// Data, forms' Data (which only reads the owner registry), a later module
// adding the customer owner, then documents' Jobs, which freezes it. Forms
// publishes its service and mounts its routes; no database is opened.
func TestFormsHooksWithDocuments(t *testing.T) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	reg := settings.NewRegistry()
	for _, defs := range [][]settings.Def{documents.Settings(), forms.Settings()} {
		if err := reg.Register(defs...); err != nil {
			t.Fatal(err)
		}
	}
	deps := server.Deps{}
	c := &module.Context{Deps: &deps, FieldKey: key, Settings: &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}}
	dm := DocumentsModule()
	if err := dm.Data(c); err != nil {
		t.Fatalf("documents Data: %v", err)
	}
	before := len(deps.Data.Modules)
	if err := FormsModule().Data(c); err != nil {
		t.Fatalf("forms Data: %v", err)
	}
	if svc, ok := module.Get[*formsvc.Service](c, ServiceForms); !ok || svc == nil {
		t.Fatal("forms service not published")
	}
	mounted := 0
	for _, r := range deps.Data.Modules[before:] {
		if !strings.Contains(r.Pattern, " /v1/forms/") {
			t.Errorf("forms mounted %q", r.Pattern)
		}
		mounted++
	}
	if mounted == 0 {
		t.Fatal("no forms routes")
	}
	docs, _ := module.Get[*documents.Service](c, documents.ServiceName)
	allow := func(ctx context.Context, a authz.Actor, id string) error { return nil }
	owner := documents.Owner{Type: formsLinkOwnerType, Module: "customers", Class: phiguard.P1, MayRead: allow, MayWrite: allow,
		Exists: func(ctx context.Context, tenantID, id string) error { return nil }}
	if err := docs.Owners().AddOwner(owner); err != nil {
		t.Fatalf("customer owner after forms: %v", err)
	}
	dm.Jobs(c)
	owner.Type = "synth.late"
	if docs.Owners().AddOwner(owner) == nil {
		t.Fatal("owners not frozen by documents' Jobs")
	}
}
