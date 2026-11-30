//go:build !assembly || m_ai

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"newmill-platform/client/coreclient"
)

const fakeSuggestion = "5a5a5a5a-0000-4000-8000-0000000000a1"

// aiFake is the window's fake server with the ai routes on.
type aiFake struct {
	*fakeAPI
}

func (a *aiFake) AIActions(context.Context, string) (coreclient.AIActions, error) {
	return coreclient.AIActions{Available: true}, nil
}
func (a *aiFake) RequestAISuggestion(context.Context, string, string) (coreclient.AISuggestion, error) {
	return coreclient.AISuggestion{}, nil
}
func (a *aiFake) AISuggestion(context.Context, string) (coreclient.AISuggestion, error) {
	return coreclient.AISuggestion{}, nil
}
func (a *aiFake) DecideAISuggestion(_ context.Context, id, decision string) error {
	a.log("decide:" + id + ":" + decision)
	return nil
}

func (a *aiFake) called(s string) bool {
	for _, c := range a.calls {
		if c == s {
			return true
		}
	}
	return false
}

func signedInAI(t *testing.T) (*liveHandler, *aiFake) {
	t.Helper()
	m := &aiFake{fakeAPI: &fakeAPI{role: "clinician"}}
	h := newLiveHandler(m, time.UTC)
	h.clock = func() time.Time { return time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC) }
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	if rec := send(h, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}}); rec.Header().Get("Location") != "/" {
		t.Fatalf("sign-in went to %q", rec.Header().Get("Location"))
	}
	return h, m
}

// The box: the label, the text escaped as plain text (no tag, no link
// survives), the copy button and the discard form.
func TestAISuggestionBox(t *testing.T) {
	s := coreclient.AISuggestion{ID: fakeSuggestion, Status: "ready",
		Text: `SYNTH <script>alert(1)</script> [x](javascript:alert(1)) <a href="http://example.invalid">y</a> **bold**`}
	box := string(aiSuggestionBox(s, "note-body", "/clients/x"))
	for _, want := range []string{"AI suggestion: check before use", "&lt;script&gt;", "&lt;a href=", "**bold**",
		`data-ai-target="note-body"`, "Copy into form", `action="/ai/discard"`, ">Discard</button>", `value="/clients/x"`} {
		if !strings.Contains(box, want) {
			t.Errorf("box lacks %q:\n%s", want, box)
		}
	}
	for _, bad := range []string{"<script>", "<a href", "<strong>bold"} {
		if strings.Contains(box, bad) {
			t.Errorf("box holds %q", bad)
		}
	}
	if strings.Count(box, "<a ") != 0 {
		t.Error("box holds a link")
	}
	// Fields fill one owner field each; choices fill the target.
	f := string(aiSuggestionBox(coreclient.AISuggestion{ID: fakeSuggestion, Status: "ready", Fields: map[string]string{"step": "SYNTH s", "goal": "SYNTH g"}}, "plan", "/"))
	if !strings.Contains(f, `data-ai-target="plan-goal"`) || !strings.Contains(f, `data-ai-target="plan-step"`) || strings.Index(f, "plan-goal") > strings.Index(f, "plan-step") {
		t.Fatalf("fields box %s", f)
	}
	if c := string(aiSuggestionBox(coreclient.AISuggestion{ID: fakeSuggestion, Status: "ready", Choice: "calm"}, "mood", "/")); !strings.Contains(c, ">calm</pre>") {
		t.Fatalf("choice box %s", c)
	}
	for _, st := range []string{"queued", "failed", "expired", "used"} {
		if aiSuggestionBox(coreclient.AISuggestion{ID: fakeSuggestion, Status: st, Text: "SYNTH"}, "x", "/") != "" {
			t.Errorf("%s rendered", st)
		}
	}
	if aiSuggestionBox(coreclient.AISuggestion{ID: `x" onclick="y`, Status: "ready", Text: "SYNTH"}, "x", "/") != "" {
		t.Error("a bad id rendered")
	}
	if b := string(aiSuggestionBox(s, "x", "//evil.example/")); !strings.Contains(b, `name="back" value="/"`) {
		t.Error("an outside return path survived")
	}
}

func TestAIDiscardAndScript(t *testing.T) {
	h, m := signedInAI(t)
	rec := send(h, http.MethodGet, "/ai/box.js", nil)
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Type"), "javascript") || !strings.Contains(rec.Body.String(), "data-ai-copy") {
		t.Fatalf("script %d", rec.Code)
	}
	rec = send(h, http.MethodPost, "/ai/discard", url.Values{"id": {fakeSuggestion}, "back": {"/clients/x"}})
	if rec.Header().Get("Location") != "/clients/x" || !m.called("decide:"+fakeSuggestion+":discarded") {
		t.Fatalf("discard %d %q %v", rec.Code, rec.Header().Get("Location"), m.calls)
	}
	n := len(m.calls)
	rec = send(h, http.MethodPost, "/ai/discard", url.Values{"id": {"nope"}, "back": {"https://example.invalid"}})
	if rec.Header().Get("Location") != "/" || len(m.calls) != n {
		t.Fatal("a bad discard went through")
	}
	if rec := send(h, http.MethodGet, "/ai", nil); rec.Code != 404 {
		t.Fatalf("/ai = %d", rec.Code)
	}
	// No nav item.
	if body := send(h, http.MethodGet, "/", nil).Body.String(); strings.Contains(body, `href="/ai`) {
		t.Fatal("an ai nav link")
	}
}

// After the owner's form is saved, the decision the script marked on it
// is recorded: used, or edited.
func TestRecordAIDecision(t *testing.T) {
	h, m := signedInAI(t)
	for _, d := range []string{"used", "edited"} {
		r := httptest.NewRequest(http.MethodPost, "/clients/x/notes", strings.NewReader(url.Values{"ai_suggestion": {fakeSuggestion}, "ai_decision": {d}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		h.recordAIDecision(r)
		if !m.called("decide:" + fakeSuggestion + ":" + d) {
			t.Fatalf("%s not recorded: %v", d, m.calls)
		}
	}
	n := len(m.calls)
	for _, v := range []url.Values{{}, {"ai_suggestion": {"nope"}, "ai_decision": {"used"}}, {"ai_suggestion": {fakeSuggestion}, "ai_decision": {"discarded"}}} {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(v.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		h.recordAIDecision(r)
	}
	if len(m.calls) != n {
		t.Fatal("a bad mark was recorded")
	}
}
