package formsportal_test

import (
	"context"
	"crypto/rand"
	"errors"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/forms"
	"newmill-platform/internal/modules/forms/formsportal"
	"newmill-platform/internal/modules/forms/formsvc"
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

type rig struct {
	svc    *formsvc.Service
	set    *settings.Settings
	pages  *formsportal.Pages
	tenant string
	admin  authz.Actor
	used   bool
	missed int
}

func setup(t *testing.T) *rig {
	t.Helper()
	g := &rig{tenant: newID(t)}
	reg := settings.NewRegistry()
	if err := reg.Register(forms.Settings()...); err != nil {
		t.Fatal(err)
	}
	g.set = &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	allow := func(ctx context.Context, a authz.Actor, id string) error { return nil }
	owners := func(typ string) (formsvc.Owner, bool) {
		if typ != "customer" {
			return formsvc.Owner{}, false
		}
		return formsvc.Owner{Exists: func(ctx context.Context, tenantID, id string) error { return nil }, MayRead: allow, MayWrite: allow}, true
	}
	svc, err := formsvc.New(formsvc.Config{Store: formsvc.NewMemoryStore(), Owners: owners, Settings: g.set,
		Writer: audit.NewWriter(audit.NewMemoryStore()), FieldKey: key, Source: "test", Synthetic: true, LinkOwnerType: "customer"})
	if err != nil {
		t.Fatal(err)
	}
	g.svc = svc
	g.admin = authz.Actor{TenantID: g.tenant, UserID: newID(t), Role: authz.RoleAdmin, MFAVerified: true}
	shell := func(w http.ResponseWriter, status int, title string, main template.HTML) error {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		_, err := w.Write([]byte("<title>" + template.HTMLEscapeString(title) + "</title>" + string(main)))
		return err
	}
	g.pages, err = formsportal.New(svc, shell, func(w http.ResponseWriter) { g.missed++; w.WriteHeader(http.StatusNotFound) })
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// response makes a draft (or, with answers, submitted) response for cust-1
// to a one-signer form.
func (g *rig) response(t *testing.T, submit bool) forms.Response {
	t.Helper()
	ctx := context.Background()
	tp, err := g.svc.CreateTemplate(ctx, g.admin, "SYNTH Consent")
	if err != nil {
		t.Fatal(err)
	}
	d := forms.Definition{Fields: []forms.Field{
		{Key: "intro", Label: "About", Kind: forms.KindInfo, Text: "SYNTH paragraph."},
		{Key: "full_name", Label: "Full name", Kind: forms.KindText, Required: true},
		{Key: "agree", Label: "Agree?", Kind: forms.KindYesNo, Required: true},
	}, Signature: forms.SignatureOneSigner, Statement: "SYNTH I agree to the above."}
	if _, err := g.svc.SaveDraft(ctx, g.admin, tp.ID, d); err != nil {
		t.Fatal(err)
	}
	v, err := g.svc.Publish(ctx, g.admin, tp.ID)
	if err != nil {
		t.Fatal(err)
	}
	r, err := g.svc.StartResponse(ctx, g.admin, formsvc.StartInput{VersionID: v.ID, OwnerType: "customer", OwnerID: "cust-1"})
	if err != nil {
		t.Fatal(err)
	}
	if submit {
		if err := g.svc.SaveAnswers(ctx, g.admin, r.ID, forms.Answers{"full_name": secret, "agree": "yes"}); err != nil {
			t.Fatal(err)
		}
		if err := g.svc.Submit(ctx, g.admin, r.ID); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func (g *rig) opened(t *testing.T, r forms.Response) formsportal.Opened {
	return formsportal.Opened{
		Link: formsvc.Link{ID: newID(t), TenantID: g.tenant, SubjectID: "cust-1", RefID: r.ID, BirthDateChecked: true},
		CSRF: "csrf-token-value",
		Complete: func(ctx context.Context, write func(tx pgx.Tx) error) error {
			if g.used {
				return formsvc.ErrLinkClosed
			}
			if err := write(nil); err != nil {
				return err
			}
			g.used = true
			return nil
		}}
}

func (g *rig) do(method string, form url.Values, o formsportal.Opened) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/portal/l/x", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if method == http.MethodPost {
		_ = req.ParseForm()
	}
	w := httptest.NewRecorder()
	g.pages.Serve(w, req, o)
	return w
}

func TestSigningPage(t *testing.T) {
	g := setup(t)
	r := g.response(t, false)
	o := g.opened(t, r)

	w := g.do(http.MethodGet, nil, o)
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, `name="csrf" value="csrf-token-value"`) ||
		!strings.Contains(body, `name="f_full_name"`) || !strings.Contains(body, forms.DefaultConsentText) ||
		!strings.Contains(body, "SYNTH I agree to the above.") || !strings.Contains(body, "SYNTH paragraph.") {
		t.Fatalf("GET: %d\n%s", w.Code, body)
	}
	for _, word := range []string{"clinic", "legally", "ESIGN", "UETA", "binding"} {
		if strings.Contains(strings.ToLower(body), strings.ToLower(word)) {
			t.Errorf("page says %q", word)
		}
	}

	base := url.Values{"step": {"sign"}, "csrf": {"csrf-token-value"}, "f_full_name": {"<b>" + secret + "</b>"}, "f_agree": {"yes"},
		"typed_name": {"SYNTH Avery Quill"}}
	w = g.do(http.MethodPost, base, o)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "Tick the box") {
		t.Fatalf("no consent: %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "<b>"+secret) || !strings.Contains(w.Body.String(), "&lt;b&gt;"+secret) {
		t.Fatal("answer not escaped on the page")
	}

	missing := url.Values{}
	for k, v := range base {
		missing[k] = v
	}
	missing.Set("consent", "yes")
	missing.Del("f_agree")
	w = g.do(http.MethodPost, missing, o)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "Please answer this question.") {
		t.Fatalf("missing answer: %d", w.Code)
	}
	noName := url.Values{}
	for k, v := range base {
		noName[k] = v
	}
	noName.Set("consent", "yes")
	noName.Set("typed_name", "   ")
	if w = g.do(http.MethodPost, noName, o); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "Type your full name") {
		t.Fatalf("no name: %d", w.Code)
	}
	if g.used {
		t.Fatal("link used by a refused post")
	}

	good := url.Values{}
	for k, v := range base {
		good[k] = v
	}
	good.Set("consent", "yes")
	good.Set("f_full_name", secret)
	w = g.do(http.MethodPost, good, o)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Thank you") || !g.used {
		t.Fatalf("sign: %d %s", w.Code, w.Body.String())
	}
	f, err := g.svc.Get(context.Background(), g.admin, r.ID)
	if err != nil || f.Response.Status != forms.StatusSigned || f.Answers["full_name"] != secret || f.Signature.PortalLinkID != o.Link.ID {
		t.Fatalf("after signing: %v", err)
	}

	// The same link again: the response is signed, so the page is the
	// one every unusable link gets.
	if w = g.do(http.MethodGet, nil, o); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "isn't available") {
		t.Fatalf("GET after signing: %d", w.Code)
	}
	if w = g.do(http.MethodPost, good, o); w.Code != http.StatusNotFound {
		t.Fatalf("POST after signing: %d", w.Code)
	}
	if w = g.do(http.MethodPut, nil, o); g.missed != 1 {
		t.Fatalf("PUT: %d", w.Code)
	}
	if w = g.do(http.MethodPost, url.Values{"step": {"other"}}, o); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown step: %d", w.Code)
	}
}

func TestSubmittedAndDrawnOnly(t *testing.T) {
	g := setup(t)
	r := g.response(t, true)
	o := g.opened(t, r)
	w := g.do(http.MethodGet, nil, o)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `name="f_full_name"`) || !strings.Contains(w.Body.String(), secret) {
		t.Fatalf("submitted view: %d", w.Code)
	}
	if err := g.set.Set(context.Background(), g.tenant, forms.SettingSignatureKinds, forms.KindsDrawn, g.admin.UserID, time.Now()); err != nil {
		t.Fatal(err)
	}
	w = g.do(http.MethodGet, nil, o)
	if !strings.Contains(w.Body.String(), "can't take yet") || strings.Contains(w.Body.String(), `name="typed_name"`) {
		t.Fatal("drawn-only page offers typed signing")
	}
	w = g.do(http.MethodPost, url.Values{"step": {"sign"}, "consent": {"yes"}, "typed_name": {"SYNTH Avery"}}, o)
	if w.Code != http.StatusUnprocessableEntity || g.used {
		t.Fatalf("typed post under drawn only: %d", w.Code)
	}
}

func TestNewRefusesMissingParts(t *testing.T) {
	if _, err := formsportal.New(nil, nil, nil); err == nil {
		t.Fatal("New without parts")
	}
	_ = errors.New
}
