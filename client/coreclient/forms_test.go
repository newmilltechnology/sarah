//go:build !assembly || m_forms

package coreclient

import (
	"context"
	"io"
	"net/http"
	"sync"
	"testing"
)

// formServer answers the forms and signing-link routes and records each
// call as "METHOD path?query body".
type formServer struct {
	mu    sync.Mutex
	calls []string
}

func (s *formServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.calls = append(s.calls, r.Method+" "+r.URL.RequestURI()+" "+string(b))
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.Method + " " + r.URL.Path {
	case "GET /v1/forms/templates":
		_, _ = io.WriteString(w, `{"templates":[{"id":"t1","name":"SYNTH Consent","status":"active","created_at":"2026-11-22T09:00:00Z"}]}`)
	case "POST /v1/forms/templates", "POST /v1/forms/responses":
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"n1"}`)
	case "GET /v1/forms/templates/t1":
		_, _ = io.WriteString(w, `{"template":{"id":"t1","name":"SYNTH Consent","status":"active"},"versions":[{"id":"v1","template_id":"t1","version":1,"definition":{"fields":[{"key":"a","label":"SYNTH A","kind":"text","class":1}],"signature":"one_signer"}}]}`)
	case "POST /v1/forms/templates/t1/publish":
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"version":{"id":"v2","version":2}}`)
	case "GET /v1/forms/responses":
		_, _ = io.WriteString(w, `{"responses":[{"id":"r1","status":"draft"}]}`)
	case "GET /v1/forms/responses/r1":
		_, _ = io.WriteString(w, `{"response":{"id":"r1","status":"signed"},"version":{"id":"v1"},"answers":{"a":"SYNTH x"},"signature":{"id":"s1","signer_kind":"portal","portal_link_id":"l1"}}`)
	case "GET /v1/forms/sign-terms":
		_, _ = io.WriteString(w, `{"consent_text":"SYNTH consent","typed":true,"drawn":false}`)
	case "POST /v1/forms/responses/r1/sign", "POST /v1/forms/responses/r1/pdf":
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"signature":{"id":"s1","document_sha256":"ab"}}`)
	case "GET /v1/forms/responses/r1/verify":
		_, _ = io.WriteString(w, `{"match":true,"pdf_match":false}`)
	case "POST /v1/portal/links":
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"link_id":"l1","purpose":"forms.sign","subject_id":"c1","ref_id":"r1","expires_at":"2026-11-30T00:00:00Z","path":"/p/SYNTH","url":"https://x.test/p/SYNTH"}`)
	case "GET /v1/portal/subjects/c1/links":
		_, _ = io.WriteString(w, `[{"link_id":"l1","purpose":"forms.sign","subject_id":"c1","ref_id":"r1","state":"open"}]`)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func TestFormCalls(t *testing.T) {
	srv := &formServer{}
	c, _ := newClientForServer(t, srv)
	c.token = "SYNTH-token-forms"
	ctx := context.Background()
	fail := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	ts, err := c.FormTemplates(ctx)
	fail("templates", err)
	if len(ts) != 1 || ts[0].Name != "SYNTH Consent" {
		t.Fatalf("templates %+v", ts)
	}
	id, err := c.CreateFormTemplate(ctx, "SYNTH New")
	fail("create", err)
	if id != "n1" {
		t.Fatalf("create id %q", id)
	}
	tpl, vs, err := c.FormTemplate(ctx, "t1")
	fail("template", err)
	if tpl.ID != "t1" || len(vs) != 1 || vs[0].Definition.Fields[0].Class != 1 || vs[0].Definition.Signature != "one_signer" {
		t.Fatalf("template %+v %+v", tpl, vs)
	}
	fail("draft", c.SaveFormDraft(ctx, "t1", FormDefinition{Signature: "none", Fields: []FormField{{Key: "a", Label: "SYNTH A", Kind: "choice", Class: 2, Options: []string{"x"}}}}))
	v, err := c.PublishFormTemplate(ctx, "t1")
	fail("publish", err)
	if v.Version != 2 {
		t.Fatalf("publish %+v", v)
	}
	fail("retire", c.RetireFormTemplate(ctx, "t1"))
	rs, err := c.FormResponses(ctx, "customer", "c1")
	fail("responses", err)
	if len(rs) != 1 || rs[0].Status != "draft" {
		t.Fatalf("responses %+v", rs)
	}
	_, err = c.StartFormResponse(ctx, "v1", "customer", "c1", "")
	fail("start", err)
	_, err = c.StartFormResponse(ctx, "v1", "customer", "c1", "r0")
	fail("amend", err)
	full, err := c.FormResponse(ctx, "r1")
	fail("response", err)
	if full.Answers["a"] != "SYNTH x" || full.Signature == nil || full.Signature.PortalLinkID != "l1" {
		t.Fatalf("response %+v", full)
	}
	fail("answers", c.SaveFormAnswers(ctx, "r1", map[string]string{"a": "SYNTH y"}))
	fail("submit", c.SubmitFormResponse(ctx, "r1"))
	terms, err := c.FormSignTerms(ctx)
	fail("terms", err)
	if terms.ConsentText != "SYNTH consent" || !terms.Typed || terms.Drawn {
		t.Fatalf("terms %+v", terms)
	}
	_, err = c.SignFormResponse(ctx, "r1", "in_person", "SYNTH Avery", true)
	fail("sign", err)
	chk, err := c.VerifyFormResponse(ctx, "r1")
	fail("verify", err)
	if !chk.Match || chk.PDFMatch == nil || *chk.PDFMatch {
		t.Fatalf("verify %+v", chk)
	}
	_, err = c.MakeFormPDF(ctx, "r1")
	fail("pdf", err)
	fail("void", c.VoidFormResponse(ctx, "r1", "withdrawn"))
	link, err := c.MakeSignLink(ctx, "c1", "r1", 7)
	fail("link", err)
	if link.LinkID != "l1" || link.URL != "https://x.test/p/SYNTH" {
		t.Fatalf("link %+v", link)
	}
	_, err = c.MakeSignLink(ctx, "c1", "r1", 0)
	fail("link default", err)
	ls, err := c.SignLinks(ctx, "c1")
	fail("links", err)
	if len(ls) != 1 || ls[0].RefID != "r1" || ls[0].State != "open" {
		t.Fatalf("links %+v", ls)
	}
	want := []string{
		"GET /v1/forms/templates ",
		`POST /v1/forms/templates {"name":"SYNTH New"}`,
		"GET /v1/forms/templates/t1 ",
		`PUT /v1/forms/templates/t1/draft {"fields":[{"key":"a","label":"SYNTH A","kind":"choice","options":["x"],"class":2}],"signature":"none"}`,
		"POST /v1/forms/templates/t1/publish ",
		"POST /v1/forms/templates/t1/retire ",
		"GET /v1/forms/responses?owner_id=c1&owner_type=customer ",
		`POST /v1/forms/responses {"owner_id":"c1","owner_type":"customer","version_id":"v1"}`,
		`POST /v1/forms/responses {"amends":"r0","owner_id":"c1","owner_type":"customer","version_id":"v1"}`,
		"GET /v1/forms/responses/r1 ",
		`PUT /v1/forms/responses/r1/answers {"answers":{"a":"SYNTH y"}}`,
		"POST /v1/forms/responses/r1/submit ",
		"GET /v1/forms/sign-terms ",
		`POST /v1/forms/responses/r1/sign {"consent":true,"kind":"typed","signer_kind":"in_person","typed_name":"SYNTH Avery"}`,
		"GET /v1/forms/responses/r1/verify ",
		"POST /v1/forms/responses/r1/pdf ",
		`POST /v1/forms/responses/r1/void {"reason":"withdrawn"}`,
		`POST /v1/portal/links {"lifetime_days":7,"purpose":"forms.sign","ref_id":"r1","subject_id":"c1"}`,
		`POST /v1/portal/links {"purpose":"forms.sign","ref_id":"r1","subject_id":"c1"}`,
		"GET /v1/portal/subjects/c1/links?purpose=forms.sign ",
	}
	if len(srv.calls) != len(want) {
		t.Fatalf("calls %q", srv.calls)
	}
	for i := range want {
		if srv.calls[i] != want[i] {
			t.Errorf("call %d = %q, want %q", i, srv.calls[i], want[i])
		}
	}
}
