package llamacpp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"newmill-platform/internal/modules/ai"
	"newmill-platform/internal/phiguard"
)

var pinned = strings.Repeat("ab", 32)

// fakeServer is a stand-in llama-server on loopback: it reports a model id
// and answers chat requests with a fixed content. It never runs a model.
type fakeServer struct {
	mu       sync.Mutex
	modelID  string
	content  string
	finish   string
	bodies   []map[string]any
	auth     []string
	chatHits int
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/health":
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	case "/v1/models":
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": f.modelID}}})
	case "/v1/chat/completions":
		f.chatHits++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.bodies = append(f.bodies, body)
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		fin := f.finish
		if fin == "" {
			fin = "stop"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": f.content}, "finish_reason": fin}},
			"usage":   map[string]any{"prompt_tokens": 42, "completion_tokens": 7},
		})
	case "/redirect":
		http.Redirect(w, r, "http://203.0.113.9/", http.StatusFound)
	default:
		http.NotFound(w, r)
	}
}

func start(t *testing.T) (*fakeServer, string) {
	t.Helper()
	f := &fakeServer{modelID: "sha256:" + pinned, content: "SYNTH suggestion"}
	srv := httptest.NewServer(f) // listens on 127.0.0.1
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func TestNewRefusesNonLoopback(t *testing.T) {
	for _, ep := range []string{
		"http://10.0.0.5:8080", "http://192.168.1.2:8080", "http://localhost:8080", "http://example.com",
		"http://[::ffff:8.8.8.8]:80", "http://0.0.0.0:8080", "http://[fe80::1%25eth0]:80",
	} {
		if _, err := New(Config{Endpoint: ep, ModelSHA256: pinned}); !errors.Is(err, ErrNotLoopback) {
			t.Errorf("%s: %v", ep, err)
		}
	}
	for _, ep := range []string{"ftp://127.0.0.1", "http://127.0.0.1:8080/v1", "http://u:p@127.0.0.1", "http://127.0.0.1?x=1", "127.0.0.1:8080", ""} {
		if _, err := New(Config{Endpoint: ep, ModelSHA256: pinned}); !errors.Is(err, ErrConfig) {
			t.Errorf("%s: %v", ep, err)
		}
	}
	for _, ep := range []string{"http://127.0.0.1:8080", "http://127.5.5.5:8080/", "http://[::1]:8080", "https://[::ffff:127.0.0.1]:8443"} {
		if _, err := New(Config{Endpoint: ep, ModelSHA256: pinned}); err != nil {
			t.Errorf("%s refused: %v", ep, err)
		}
	}
}

func TestNewRefusesBadConfig(t *testing.T) {
	for _, sha := range []string{"", "abc", strings.Repeat("AB", 32), strings.Repeat("g", 64)} {
		if _, err := New(Config{Endpoint: "http://127.0.0.1:1", ModelSHA256: sha}); !errors.Is(err, ErrConfig) {
			t.Errorf("sha %q: %v", sha, err)
		}
	}
	for _, name := range []string{"PATH", "NEWMILL_DB_DSN", "NEWMILL_FIELD_KEY", "NEWMILL_M_OTHER_KEY", "newmill_m_ai_key"} {
		if _, err := New(Config{Endpoint: "http://127.0.0.1:1", ModelSHA256: pinned, KeyEnv: name}); !errors.Is(err, ErrConfig) {
			t.Errorf("key env %s: %v", name, err)
		}
	}
}

func TestFromEnv(t *testing.T) {
	if _, ok, err := FromEnv(func(string) string { return "" }); ok || err != nil {
		t.Fatalf("no endpoint: %v %v", ok, err)
	}
	env := map[string]string{EnvEndpoint: "http://10.1.1.1:8080", EnvModelSHA: pinned}
	if _, ok, err := FromEnv(func(k string) string { return env[k] }); !ok || !errors.Is(err, ErrNotLoopback) {
		t.Fatalf("not loopback: %v %v", ok, err)
	}
}

func TestModelCheck(t *testing.T) {
	f, url := start(t)
	b, err := New(Config{Endpoint: url, ModelSHA256: pinned})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := b.Health(ctx); err != nil {
		t.Fatalf("health: %v", err)
	}
	if err := b.CheckAtStart(ctx); err != nil {
		t.Fatalf("match: %v", err)
	}
	if id, sha := b.Model(); id != "sha256:"+pinned || sha != pinned {
		t.Fatalf("model %s %s", id, sha)
	}
	f.mu.Lock()
	f.modelID = strings.Repeat("cd", 32)
	f.mu.Unlock()
	b2, _ := New(Config{Endpoint: url, ModelSHA256: pinned})
	if err := b2.CheckAtStart(ctx); !errors.Is(err, ErrModelMismatch) {
		t.Fatalf("mismatch at start: %v", err)
	}
	// A mismatched model never gets a request.
	if _, _, err := b2.Complete(ctx, ai.Prompt{Output: ai.OutputText, MaxTokens: 10}); phiguard.ClientOf(err).Code != ai.CodeUnavailable || f.chatHits != 0 {
		t.Fatalf("complete on mismatch: %v, %d hits", err, f.chatHits)
	}
	// A server that is not there yet does not stop start-up.
	b3, _ := New(Config{Endpoint: "http://127.0.0.1:1", ModelSHA256: pinned})
	if err := b3.CheckAtStart(ctx); err != nil {
		t.Fatalf("unreachable at start: %v", err)
	}
}

func TestCompleteRequest(t *testing.T) {
	f, url := start(t)
	key := "SYNTH-key-1"
	env := func(k string) string {
		if k == "NEWMILL_M_AI_KEY" {
			return key
		}
		return ""
	}
	b, err := New(Config{Endpoint: url, ModelSHA256: pinned, KeyEnv: "NEWMILL_M_AI_KEY", Env: env})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	out, u, err := b.Complete(ctx, ai.Prompt{System: "SYNTH sys", User: "SYNTH user", Output: ai.OutputText, MaxTokens: 99})
	if err != nil || out.Content != "SYNTH suggestion" || u.TokensIn != 42 || u.TokensOut != 7 {
		t.Fatalf("Complete = %v %v %v", out.Content, u, err)
	}
	body := f.bodies[0]
	if body["cache_prompt"] != false || body["max_tokens"] != float64(99) || body["stream"] != false || body["model"] != "sha256:"+pinned {
		t.Fatalf("body %v", body)
	}
	for _, k := range []string{"tools", "tool_choice", "functions", "json_schema"} {
		if _, ok := body[k]; ok {
			t.Errorf("text request carries %s", k)
		}
	}
	msgs, _ := body["messages"].([]any)
	if len(msgs) != 2 || msgs[0].(map[string]any)["role"] != "system" || msgs[1].(map[string]any)["role"] != "user" {
		t.Fatalf("messages %v", msgs)
	}
	if f.auth[0] != "Bearer SYNTH-key-1" {
		t.Fatal("key not sent")
	}
	// The key is read at each call.
	key = "SYNTH-key-2"
	_, _, _ = b.Complete(ctx, ai.Prompt{Output: ai.OutputChoice, Choices: []string{"a", "b"}, MaxTokens: 5})
	if f.auth[1] != "Bearer SYNTH-key-2" {
		t.Fatal("key not read at call time")
	}
	if _, ok := f.bodies[1]["json_schema"].(map[string]any); !ok {
		t.Fatal("choice request has no json_schema")
	}
	f.mu.Lock()
	f.finish = "length"
	f.mu.Unlock()
	if _, _, err := b.Complete(ctx, ai.Prompt{Output: ai.OutputText, MaxTokens: 5}); phiguard.ClientOf(err).Code != ai.CodeInvalidOutput {
		t.Fatalf("cut off: %v", err)
	}
	// Errors carry a code, never the server's words.
	if err := (&phiguard.ClientError{Code: ai.CodeUnavailable}); strings.Contains(err.Error(), "SYNTH") {
		t.Fatal("error text")
	}
}

func TestNoRedirectNoProxy(t *testing.T) {
	_, url := start(t)
	b, _ := New(Config{Endpoint: url, ModelSHA256: pinned})
	req, _ := b.req(context.Background(), http.MethodGet, "/redirect", nil)
	_, status, err := b.send(req)
	if err != nil || status != http.StatusFound {
		t.Fatalf("redirect followed: %d %v", status, err)
	}
	tr := loopbackTransport()
	if tr.Proxy != nil {
		t.Fatal("transport uses a proxy")
	}
	if _, err := tr.DialContext(context.Background(), "tcp", "203.0.113.9:80"); !errors.Is(err, ErrNotLoopback) {
		t.Fatalf("dialled off the machine: %v", err)
	}
	if b.Ceiling() != phiguard.P1 || b.Name() != "llamacpp" {
		t.Fatal("ceiling or name")
	}
}
