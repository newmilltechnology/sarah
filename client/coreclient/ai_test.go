//go:build !assembly || m_ai

package coreclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// aiServer answers the ai routes and records each call as
// "METHOD path?query body".
type aiServer struct {
	mu    sync.Mutex
	calls []string
}

func (s *aiServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.calls = append(s.calls, r.Method+" "+r.URL.RequestURI()+" "+string(b))
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/v1/ai/actions":
		_, _ = io.WriteString(w, `{"available":true,"actions":[{"id":"synthmod.summary","title":"SYNTH summary","output":"text"}]}`)
	case r.URL.Path == "/v1/ai/suggestions" && r.Method == http.MethodPost:
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"suggestion":{"id":"s1","action_id":"synthmod.summary","subject_id":"SYNTH-1","status":"queued","created_at":"2027-03-01T15:00:00Z"}}`)
	case r.URL.Path == "/v1/ai/suggestions/s1":
		_, _ = io.WriteString(w, `{"suggestion":{"id":"s1","status":"ready","text":"SYNTH-SECRET text","created_at":"2027-03-01T15:00:00Z"}}`)
	case r.URL.Path == "/v1/ai/suggestions/s1/decision":
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == "/v1/ai/suggestions/busy":
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":"busy"}`)
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":"not_found"}`)
	}
}

func TestAICalls(t *testing.T) {
	srv := &aiServer{}
	c, _ := newClientForServer(t, srv)
	ctx := context.Background()
	if _, err := c.AIActions(ctx, ""); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("signed out: %v", err)
	}
	c.token = "SYNTH-token-ai"
	acts, err := c.AIActions(ctx, "synthmod")
	if err != nil || !acts.Available || len(acts.Actions) != 1 || acts.Actions[0].Output != "text" {
		t.Fatalf("actions %+v %v", acts, err)
	}
	s, err := c.RequestAISuggestion(ctx, "synthmod.summary", "SYNTH-1")
	if err != nil || s.ID != "s1" || s.Status != "queued" {
		t.Fatalf("request %+v %v", s, err)
	}
	s, err = c.AISuggestion(ctx, "s1")
	if err != nil || s.Text != "SYNTH-SECRET text" {
		t.Fatalf("get %v %v", s, err)
	}
	if strings.Contains(fmt.Sprintf("%v %+v %#v", s, s, s), "SYNTH-SECRET") {
		t.Fatal("a suggestion prints its text")
	}
	if err := c.DecideAISuggestion(ctx, "s1", AIUsed); err != nil {
		t.Fatalf("decide: %v", err)
	}
	var api *APIError
	if _, err := c.AISuggestion(ctx, "busy"); !errors.As(err, &api) || api.Status != http.StatusTooManyRequests || api.Code != "busy" {
		t.Fatalf("busy: %v", err)
	}
	want := []string{
		"GET /v1/ai/actions?module=synthmod ",
		`POST /v1/ai/suggestions {"action_id":"synthmod.summary","subject_id":"SYNTH-1"}`,
		"GET /v1/ai/suggestions/s1 ",
		`POST /v1/ai/suggestions/s1/decision {"decision":"used"}`,
	}
	for i, w := range want {
		if srv.calls[i] != w {
			t.Errorf("call %d = %q, want %q", i, srv.calls[i], w)
		}
	}
}
