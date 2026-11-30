//go:build !assembly || m_forms

package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"newmill-platform/client/coreclient"
)

const (
	fakeTemplate = "6c6c6c6c-0000-4000-8000-0000000001a1"
	fakeVersion1 = "6c6c6c6c-0000-4000-8000-0000000001b1"
	fakeVersion2 = "6c6c6c6c-0000-4000-8000-0000000001b2"
	fakeResponse = "6c6c6c6c-0000-4000-8000-0000000001c1"
	fakeAmended  = "6c6c6c6c-0000-4000-8000-0000000001c2"
	fakeSignLink = "6c6c6c6c-0000-4000-8000-0000000001d1"
)

// formsFake is the window's fake server with the forms routes on.
type formsFake struct {
	*fakeAPI
	off       bool
	status    string
	draft     *coreclient.FormDefinition
	versions  []coreclient.FormVersion
	saved     *coreclient.FormDefinition
	answers   map[string]string
	submitErr error
	signed    bool
	terms     coreclient.FormSignTerms
	check     coreclient.FormCheck
	linkErr   error
}

var notFound = &coreclient.APIError{Status: 404, Code: "not_found"}

func newFormsFake(role string) *formsFake {
	def := coreclient.FormDefinition{Signature: "one_signer", Statement: "SYNTH I confirm <this>.", Fields: []coreclient.FormField{
		{Key: "intro", Label: "SYNTH About", Kind: "info", Text: "SYNTH Read this first."},
		{Key: "full_name", Label: "SYNTH Full name", Kind: "text", Required: true, Class: 1},
		{Key: "agree", Label: "SYNTH Agree", Kind: "yesno", Class: 1},
		{Key: "colour", Label: "SYNTH Colour", Kind: "choice", Class: 2, Options: []string{"SYNTH Red", "SYNTH Blue"}},
	}}
	at := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	return &formsFake{fakeAPI: &fakeAPI{role: role}, status: "draft",
		versions: []coreclient.FormVersion{
			{ID: fakeVersion1, TemplateID: fakeTemplate, TemplateName: "SYNTH Consent", Version: 1, Definition: def, PublishedAt: at},
			{ID: fakeVersion2, TemplateID: fakeTemplate, TemplateName: "SYNTH Consent", Version: 2, Definition: def, PublishedAt: at.Add(time.Hour)},
		},
		answers: map[string]string{"full_name": "SYNTH <Avery>"},
		terms:   coreclient.FormSignTerms{ConsentText: "SYNTH I agree to sign electronically.", Typed: true, Drawn: true},
		check:   coreclient.FormCheck{Match: true}}
}

func (m *formsFake) FormTemplates(ctx context.Context) ([]coreclient.FormTemplate, error) {
	if m.off {
		return nil, notFound
	}
	return []coreclient.FormTemplate{{ID: fakeTemplate, Name: "SYNTH Consent", Status: "active", Draft: m.draft},
		{ID: "6c6c6c6c-0000-4000-8000-0000000001a2", Name: "SYNTH Old", Status: "retired"}}, nil
}
func (m *formsFake) CreateFormTemplate(ctx context.Context, name string) (string, error) {
	m.log("create:" + name)
	return fakeTemplate, nil
}
func (m *formsFake) FormTemplate(ctx context.Context, id string) (coreclient.FormTemplate, []coreclient.FormVersion, error) {
	if id != fakeTemplate {
		return coreclient.FormTemplate{}, nil, notFound
	}
	return coreclient.FormTemplate{ID: id, Name: "SYNTH Consent", Status: "active", Draft: m.draft}, m.versions, nil
}
func (m *formsFake) SaveFormDraft(ctx context.Context, id string, d coreclient.FormDefinition) error {
	m.log("draft:" + id)
	m.saved = &d
	return nil
}
func (m *formsFake) PublishFormTemplate(ctx context.Context, id string) (coreclient.FormVersion, error) {
	m.log("publish:" + id)
	return coreclient.FormVersion{}, nil
}
func (m *formsFake) RetireFormTemplate(ctx context.Context, id string) error {
	m.log("retire:" + id)
	return nil
}
func (m *formsFake) response() coreclient.FormResponse {
	return coreclient.FormResponse{ID: fakeResponse, TemplateID: fakeTemplate, TemplateName: "SYNTH Consent", VersionID: fakeVersion1,
		Version: 1, OwnerType: "customer", OwnerID: fakeClient, Status: m.status, CreatedAt: time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)}
}
func (m *formsFake) FormResponses(ctx context.Context, ownerType, ownerID string) ([]coreclient.FormResponse, error) {
	m.log("responses:" + ownerType + ":" + ownerID)
	return []coreclient.FormResponse{m.response()}, nil
}
func (m *formsFake) StartFormResponse(ctx context.Context, versionID, ownerType, ownerID, amends string) (string, error) {
	m.log("start:" + versionID + ":" + ownerType + ":" + ownerID + ":" + amends)
	return fakeAmended, nil
}
func (m *formsFake) FormResponse(ctx context.Context, id string) (coreclient.FormFull, error) {
	if id != fakeResponse {
		return coreclient.FormFull{}, notFound
	}
	full := coreclient.FormFull{Response: m.response(), Version: m.versions[0], Answers: m.answers}
	if m.signed {
		full.Signature = &coreclient.FormSignature{ID: "s1", Kind: "typed", SignerKind: "in_person", SignerUserID: fakeClinician,
			ConsentText: "SYNTH I agree to sign electronically.", DocumentSHA256: strings.Repeat("ab", 32),
			SignedAt: time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)}
	}
	return full, nil
}
func (m *formsFake) SaveFormAnswers(ctx context.Context, id string, answers map[string]string) error {
	m.log("answers:" + id)
	m.answers = answers
	return nil
}
func (m *formsFake) SubmitFormResponse(ctx context.Context, id string) error {
	if m.submitErr != nil {
		return m.submitErr
	}
	m.log("submit:" + id)
	return nil
}
func (m *formsFake) FormSignTerms(ctx context.Context) (coreclient.FormSignTerms, error) {
	return m.terms, nil
}
func (m *formsFake) SignFormResponse(ctx context.Context, id, signerKind, typedName string, consent bool) (coreclient.FormSignature, error) {
	if !consent {
		return coreclient.FormSignature{}, &coreclient.APIError{Status: 400, Code: "invalid"}
	}
	m.log("sign:" + id + ":" + signerKind + ":" + typedName)
	return coreclient.FormSignature{}, nil
}
func (m *formsFake) VerifyFormResponse(ctx context.Context, id string) (coreclient.FormCheck, error) {
	m.log("verify:" + id)
	return m.check, nil
}
func (m *formsFake) MakeFormPDF(ctx context.Context, id string) (coreclient.FormSignature, error) {
	m.log("pdf:" + id)
	return coreclient.FormSignature{}, nil
}
func (m *formsFake) VoidFormResponse(ctx context.Context, id, reason string) error {
	m.log("void:" + id + ":" + reason)
	return nil
}
func (m *formsFake) MakeSignLink(ctx context.Context, customerID, responseID string, days int) (coreclient.SignLink, error) {
	if m.linkErr != nil {
		return coreclient.SignLink{}, m.linkErr
	}
	m.log("link:" + customerID + ":" + responseID)
	return coreclient.SignLink{LinkID: fakeSignLink, RefID: responseID, ExpiresAt: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC),
		Path: "/portal/l/SYNTH-TOKEN", URL: "https://portal.example.test/portal/l/SYNTH-TOKEN"}, nil
}
func (m *formsFake) SignLinks(ctx context.Context, customerID string) ([]coreclient.SignLinkStatus, error) {
	at := time.Date(2026, 11, 22, 11, 0, 0, 0, time.UTC)
	return []coreclient.SignLinkStatus{
		{LinkID: fakeSignLink, RefID: fakeResponse, CreatedAt: at, ExpiresAt: at.Add(72 * time.Hour), State: "open"},
		{LinkID: "6c6c6c6c-0000-4000-8000-0000000001d2", RefID: "6c6c6c6c-0000-4000-8000-0000000001ff", CreatedAt: at, ExpiresAt: at, State: "used"},
	}, nil
}
func (m *formsFake) RevokePortalLink(ctx context.Context, linkID string) error {
	m.log("revoke:" + linkID)
	return nil
}

func (m *formsFake) called(s string) bool {
	for _, c := range m.calls {
		if c == s {
			return true
		}
	}
	return false
}

func signedInForms(t *testing.T, role string) (*liveHandler, *formsFake) {
	t.Helper()
	m := newFormsFake(role)
	h := newLiveHandler(m, time.UTC)
	h.clock = func() time.Time { return time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC) }
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	if rec := send(h, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}}); rec.Header().Get("Location") != "/" {
		t.Fatalf("sign-in went to %q", rec.Header().Get("Location"))
	}
	return h, m
}

func TestFormsOff(t *testing.T) {
	h, m := signedInForms(t, "admin")
	m.off = true
	body := send(h, http.MethodGet, "/forms", nil).Body.String()
	if !strings.Contains(body, "Forms are off") || strings.Contains(body, "Make template") {
		t.Fatal("off page not shown")
	}
	if !strings.Contains(body, `href="/forms">Forms</a>`) {
		t.Fatal("no nav link")
	}
	hp, _ := signedIn(t, "admin")
	if body := send(hp, http.MethodGet, "/forms", nil).Body.String(); !strings.Contains(body, "Forms are off") {
		t.Fatal("no-forms API not shown as off")
	}
	for _, k := range navKeys(coreclient.Me{Build: "property"}) {
		if k == "forms" {
			t.Fatal("property build shows forms")
		}
	}
}

func TestFormsHomeAndStart(t *testing.T) {
	h, m := signedInForms(t, "front_desk")
	body := send(h, http.MethodGet, "/forms", nil).Body.String()
	if !strings.Contains(body, "SYNTH Consent") || !strings.Contains(body, "SYNTH &lt;Alder&gt;") || strings.Contains(body, "Make template") {
		t.Fatalf("home = %s", body)
	}
	body = send(h, http.MethodGet, "/forms?customer="+fakeClient, nil).Body.String()
	if !m.called("responses:customer:"+fakeClient) || !strings.Contains(body, `href="/forms/responses/`+fakeResponse+`"`) ||
		!strings.Contains(body, "Start a form") || strings.Contains(body, `<option value="6c6c6c6c-0000-4000-8000-0000000001a2">`) {
		t.Fatalf("customer list = %s", body)
	}
	// Start uses the template's latest version, whatever order they come in.
	rec := send(h, http.MethodPost, "/forms/responses", url.Values{"customer_id": {fakeClient}, "template_id": {fakeTemplate}})
	if rec.Header().Get("Location") != "/forms/responses/"+fakeAmended || !m.called("start:"+fakeVersion2+":customer:"+fakeClient+":") {
		t.Fatalf("start = %q %v", rec.Header().Get("Location"), m.calls)
	}
	m.versions = nil
	if body := send(h, http.MethodPost, "/forms/responses", url.Values{"customer_id": {fakeClient}, "template_id": {fakeTemplate}}).Body.String(); !strings.Contains(body, "no published version") {
		t.Fatal("unpublished start not explained")
	}
}

func TestFormsTemplateEditor(t *testing.T) {
	h, m := signedInForms(t, "admin")
	if body := send(h, http.MethodGet, "/forms", nil).Body.String(); !strings.Contains(body, "Make template") {
		t.Fatal("admin has no create")
	}
	rec := send(h, http.MethodPost, "/forms/templates", url.Values{"name": {" SYNTH New "}})
	if rec.Header().Get("Location") != "/forms/templates/"+fakeTemplate+"?notice=created" || !m.called("create:SYNTH New") {
		t.Fatalf("create = %q", rec.Header().Get("Location"))
	}
	body := send(h, http.MethodGet, "/forms/templates/"+fakeTemplate, nil).Body.String()
	if !strings.Contains(body, "starts from version 2") || !strings.Contains(body, `value="SYNTH Full name"`) || !strings.Contains(body, "Save draft") ||
		strings.Contains(body, "Publish the saved draft") {
		t.Fatalf("editor = %s", body)
	}
	// Reordered, one removed, one added from an empty row; its key comes
	// from its label.
	form := url.Values{"n": {"5"}, "signature": {"one_signer"}, "statement": {" SYNTH Statement "},
		"f0_key": {"full_name"}, "f0_label": {"SYNTH Full name"}, "f0_kind": {"text"}, "f0_class": {"1"}, "f0_required": {"1"}, "f0_order": {"2"},
		"f1_key": {"agree"}, "f1_label": {"SYNTH Agree"}, "f1_kind": {"yesno"}, "f1_class": {"1"}, "f1_order": {"3"}, "f1_remove": {"1"},
		"f2_key": {"colour"}, "f2_label": {"SYNTH Colour"}, "f2_kind": {"choice"}, "f2_class": {"2"}, "f2_options": {"SYNTH Red\r\n\r\n SYNTH Blue "}, "f2_order": {"1"},
		"f3_label": {"SYNTH 2nd: Date of visit!"}, "f3_kind": {"date"}, "f3_class": {"3"}, "f3_order": {"4"},
		"f4_label": {""}, "f4_kind": {"text"}, "f4_class": {"1"}}
	rec = send(h, http.MethodPost, "/forms/templates/"+fakeTemplate+"/draft", form)
	if rec.Header().Get("Location") != "/forms/templates/"+fakeTemplate+"?notice=saved" || m.saved == nil {
		t.Fatalf("save = %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	d := m.saved
	if d.Signature != "one_signer" || d.Statement != "SYNTH Statement" || len(d.Fields) != 3 ||
		d.Fields[0].Key != "colour" || len(d.Fields[0].Options) != 2 || d.Fields[0].Options[1] != "SYNTH Blue" || d.Fields[0].Class != 2 ||
		d.Fields[1].Key != "full_name" || !d.Fields[1].Required ||
		d.Fields[2].Key != "synth_2nd_date_of_visit" || d.Fields[2].Kind != "date" || d.Fields[2].Class != 3 {
		t.Fatalf("saved draft = %+v", d)
	}
	// A choice with no choices stays on the page with what was typed.
	m.saved = nil
	form = url.Values{"n": {"1"}, "signature": {"none"}, "f0_label": {"SYNTH Kept label"}, "f0_kind": {"choice"}, "f0_class": {"1"}}
	rec = send(h, http.MethodPost, "/forms/templates/"+fakeTemplate+"/draft", form)
	if rec.Code != 200 || m.saved != nil || !strings.Contains(rec.Body.String(), "needs its choices") || !strings.Contains(rec.Body.String(), `value="SYNTH Kept label"`) {
		t.Fatalf("bad draft = %d %s", rec.Code, rec.Body.String())
	}
	m.draft = &coreclient.FormDefinition{Signature: "none", Fields: []coreclient.FormField{{Key: "x", Label: "SYNTH X", Kind: "text", Class: 1}}}
	if body := send(h, http.MethodGet, "/forms/templates/"+fakeTemplate, nil).Body.String(); !strings.Contains(body, "Publish the saved draft") {
		t.Fatal("no publish with a draft")
	}
	for _, step := range []string{"publish", "retire"} {
		rec = send(h, http.MethodPost, "/forms/templates/"+fakeTemplate+"/"+step, url.Values{})
		if !strings.HasPrefix(rec.Header().Get("Location"), "/forms/templates/"+fakeTemplate+"?notice=") || !m.called(step+":"+fakeTemplate) {
			t.Fatalf("%s = %q", step, rec.Header().Get("Location"))
		}
	}
	hc, _ := signedInForms(t, "clinician")
	if body := send(hc, http.MethodGet, "/forms/templates/"+fakeTemplate, nil).Body.String(); strings.Contains(body, "Save draft") {
		t.Fatal("clinician sees the editor")
	}
}

func TestFieldKey(t *testing.T) {
	used := map[string]bool{"name": true}
	for in, want := range map[string]string{"Name": "name_2", "  ": "item", "1st visit": "f_1st_visit", "Café au lait": "caf_au_lait",
		strings.Repeat("a", 80): strings.Repeat("a", 50)} {
		if got := fieldKey(in, used); got != want {
			t.Errorf("fieldKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFormsFillAndSubmit(t *testing.T) {
	h, m := signedInForms(t, "front_desk")
	body := send(h, http.MethodGet, "/forms/responses/"+fakeResponse, nil).Body.String()
	if !strings.Contains(body, `name="a_full_name" maxlength="500" value="SYNTH &lt;Avery&gt;"`) || !strings.Contains(body, "SYNTH Read this first.") ||
		!strings.Contains(body, "<option>SYNTH Blue</option>") || !strings.Contains(body, "Make signing link") || strings.Contains(body, "<h2>Sign</h2>") {
		t.Fatalf("fill page = %s", body)
	}
	rec := send(h, http.MethodPost, "/forms/responses/"+fakeResponse+"/answers", url.Values{"a_full_name": {" SYNTH Avery "}, "a_agree": {""}, "submit": {"0"}})
	if rec.Header().Get("Location") != "/forms/responses/"+fakeResponse+"?notice=answers" || m.answers["full_name"] != "SYNTH Avery" || len(m.answers) != 1 {
		t.Fatalf("save = %q %v", rec.Header().Get("Location"), m.answers)
	}
	// A refused submit keeps what was typed.
	m.submitErr = &coreclient.APIError{Status: 400, Code: "invalid"}
	rec = send(h, http.MethodPost, "/forms/responses/"+fakeResponse+"/answers", url.Values{"a_full_name": {"SYNTH Typed"}, "submit": {"1"}})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "not submitted") || !strings.Contains(rec.Body.String(), `value="SYNTH Typed"`) {
		t.Fatalf("refused submit = %d %s", rec.Code, rec.Body.String())
	}
	m.submitErr = nil
	rec = send(h, http.MethodPost, "/forms/responses/"+fakeResponse+"/answers", url.Values{"a_full_name": {"SYNTH Avery"}, "submit": {"1"}})
	if rec.Header().Get("Location") != "/forms/responses/"+fakeResponse+"?notice=submitted" || !m.called("submit:"+fakeResponse) {
		t.Fatalf("submit = %q", rec.Header().Get("Location"))
	}
	if strings.Contains(rec.Header().Get("Location"), "SYNTH") {
		t.Fatal("content in the address")
	}
}

func TestFormsSign(t *testing.T) {
	h, m := signedInForms(t, "clinician")
	m.status = "submitted"
	body := send(h, http.MethodGet, "/forms/responses/"+fakeResponse, nil).Body.String()
	if !strings.Contains(body, "SYNTH I confirm &lt;this&gt;.") || !strings.Contains(body, "SYNTH I agree to sign electronically.") ||
		strings.Contains(body, `name="a_full_name"`) || !strings.Contains(body, "Start a corrected copy") {
		t.Fatalf("sign page = %s", body)
	}
	// No consent: nothing is sent and the name stays.
	rec := send(h, http.MethodPost, "/forms/responses/"+fakeResponse+"/sign", url.Values{"signer_kind": {"in_person"}, "typed_name": {"SYNTH Avery Quill"}})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "must agree") || !strings.Contains(rec.Body.String(), `value="SYNTH Avery Quill"`) {
		t.Fatalf("no-consent sign = %d", rec.Code)
	}
	for _, c := range m.calls {
		if strings.HasPrefix(c, "sign:") {
			t.Fatal("signed without consent")
		}
	}
	rec = send(h, http.MethodPost, "/forms/responses/"+fakeResponse+"/sign", url.Values{"signer_kind": {"in_person"}, "typed_name": {" SYNTH Avery Quill "}, "consent": {"1"}})
	if rec.Header().Get("Location") != "/forms/responses/"+fakeResponse+"?notice=signed" || !m.called("sign:"+fakeResponse+":in_person:SYNTH Avery Quill") {
		t.Fatalf("sign = %q %v", rec.Header().Get("Location"), m.calls)
	}
	m.terms.Typed = false
	if body := send(h, http.MethodGet, "/forms/responses/"+fakeResponse, nil).Body.String(); !strings.Contains(body, "drawn signatures only") {
		t.Fatal("drawn-only not explained")
	}
	// Signed: the record, check and PDF.
	m.status, m.signed = "signed", true
	body = send(h, http.MethodGet, "/forms/responses/"+fakeResponse, nil).Body.String()
	if !strings.Contains(body, "in person, recorded by you") || !strings.Contains(body, strings.Repeat("ab", 32)) || !strings.Contains(body, "Make the signed PDF") ||
		strings.Contains(body, "<h2>Sign</h2>") || strings.Contains(body, "Make signing link") {
		t.Fatalf("signed page = %s", body)
	}
	for check, want := range map[*coreclient.FormCheck]string{
		{Match: true}:                      "?notice=verified",
		{Match: false}:                     "?error=mismatch",
		{Match: true, PDFMatch: new(bool)}: "?error=pdf_mismatch",
	} {
		m.check = *check
		if loc := send(h, http.MethodPost, "/forms/responses/"+fakeResponse+"/verify", url.Values{}).Header().Get("Location"); loc != "/forms/responses/"+fakeResponse+want {
			t.Errorf("verify %+v = %q", *check, loc)
		}
	}
	if loc := send(h, http.MethodPost, "/forms/responses/"+fakeResponse+"/pdf", url.Values{}).Header().Get("Location"); loc != "/forms/responses/"+fakeResponse+"?notice=pdf" {
		t.Fatalf("pdf = %q", loc)
	}
}

func TestFormsSigningLinkShownOnce(t *testing.T) {
	h, m := signedInForms(t, "front_desk")
	body := send(h, http.MethodGet, "/forms/responses/"+fakeResponse, nil).Body.String()
	if !strings.Contains(body, "Close link") || strings.Contains(body, "0000000001d2") {
		t.Fatalf("link list = %s", body)
	}
	if rec := send(h, http.MethodPost, "/forms/responses/"+fakeResponse+"/link", url.Values{"days": {"31"}}); rec.Code != 200 || !strings.Contains(rec.Body.String(), "from 1 to 30") {
		t.Fatal("bad days accepted")
	}
	rec := send(h, http.MethodPost, "/forms/responses/"+fakeResponse+"/link", url.Values{"days": {"7"}})
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, "/forms/responses/"+fakeResponse+"?made=") || strings.Contains(loc, "TOKEN") || !m.called("link:"+fakeClient+":"+fakeResponse) {
		t.Fatalf("link = %q", loc)
	}
	if body := send(h, http.MethodGet, loc, nil).Body.String(); !strings.Contains(body, "https://portal.example.test/portal/l/SYNTH-TOKEN") {
		t.Fatal("made link not shown")
	}
	if body := send(h, http.MethodGet, loc, nil).Body.String(); strings.Contains(body, "SYNTH-TOKEN") || !strings.Contains(body, "shown once") {
		t.Fatal("made link shown twice")
	}
	rec = send(h, http.MethodPost, "/forms/responses/"+fakeResponse+"/revoke", url.Values{"link_id": {fakeSignLink}})
	if rec.Header().Get("Location") != "/forms/responses/"+fakeResponse+"?notice=revoked" || !m.called("revoke:"+fakeSignLink) {
		t.Fatalf("revoke = %q", rec.Header().Get("Location"))
	}
	m.linkErr = &coreclient.APIError{Status: 503, Code: "portal_off"}
	if body := send(h, http.MethodPost, "/forms/responses/"+fakeResponse+"/link", url.Values{}).Body.String(); !strings.Contains(body, "public pages are off") {
		t.Fatal("portal off not explained")
	}
}

func TestFormsAmendAndVoid(t *testing.T) {
	h, m := signedInForms(t, "admin")
	m.status = "submitted"
	rec := send(h, http.MethodPost, "/forms/responses/"+fakeResponse+"/amend", url.Values{})
	if rec.Header().Get("Location") != "/forms/responses/"+fakeAmended || !m.called("start:"+fakeVersion2+":customer:"+fakeClient+":"+fakeResponse) {
		t.Fatalf("amend = %q %v", rec.Header().Get("Location"), m.calls)
	}
	if rec := send(h, http.MethodPost, "/forms/responses/"+fakeResponse+"/void", url.Values{"reason": {"bogus"}}); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Pick why") {
		t.Fatal("unknown reason sent")
	}
	rec = send(h, http.MethodPost, "/forms/responses/"+fakeResponse+"/void", url.Values{"reason": {"wrong_owner"}})
	if rec.Header().Get("Location") != "/forms/responses/"+fakeResponse+"?notice=voided" || !m.called("void:"+fakeResponse+":wrong_owner") {
		t.Fatalf("void = %q", rec.Header().Get("Location"))
	}
	m.status = "voided"
	if body := send(h, http.MethodGet, "/forms/responses/"+fakeResponse, nil).Body.String(); strings.Contains(body, "Why void?") || strings.Contains(body, "Make signing link") {
		t.Fatal("void form still offers actions")
	}
	for _, p := range []string{"/forms/responses/" + fakeResponse + "/nope", "/forms/", "/forms/templates/" + fakeTemplate + "/nope"} {
		if rec := send(h, http.MethodPost, p, url.Values{}); rec.Code != 404 {
			t.Errorf("%s = %d", p, rec.Code)
		}
	}
	if body := send(h, http.MethodGet, "/forms/responses/6c6c6c6c-0000-4000-8000-0000000001ff", nil).Body.String(); !strings.Contains(body, "Not found") {
		t.Fatal("unknown form not reported")
	}
}
