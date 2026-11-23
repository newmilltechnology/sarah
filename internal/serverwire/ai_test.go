package serverwire

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/ai"
	"newmill-platform/internal/server"
)

// aiContext is a module context with no database and the given module
// configuration.
func aiContext(env map[string]string) *module.Context {
	deps := server.Deps{}
	return &module.Context{Deps: &deps, Env: module.EnvFrom(env), FieldKey: make([]byte, 32)}
}

// The ai module comes right after reporting, Requires nothing, and owns
// its migrations, settings, routes, purge job and worker.
func TestAIModuleWiring(t *testing.T) {
	all := All()
	if len(all) < 2 || all[0].Name != "reporting" || all[1].Name != "ai" {
		t.Fatalf("ai is not right after reporting")
	}
	m := all[1]
	if len(m.Requires) != 0 || m.Migrations == nil || m.Settings == nil || m.Data == nil || m.Jobs == nil || m.Start == nil {
		t.Fatalf("ai module %+v", m)
	}
	c := aiContext(nil)
	if err := m.Data(c); err != nil {
		t.Fatalf("Data with no endpoint: %v", err)
	}
	reg, ok := module.Get[*ai.Registry](c, ai.ServiceName)
	if !ok {
		t.Fatal("no registry published")
	}
	if len(c.Deps.Data.Modules) != 4 {
		t.Fatalf("%d routes", len(c.Deps.Data.Modules))
	}
	// No endpoint (and here no database): every route answers 503.
	for _, r := range c.Deps.Data.Modules {
		w := httptest.NewRecorder()
		r.Handler(w, httptest.NewRequest(http.MethodGet, "/", nil), authz.Actor{TenantID: "t", UserID: "u", Role: authz.RoleAdmin})
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"unavailable"`) {
			t.Errorf("%s: %d %s", r.Pattern, w.Code, w.Body.String())
		}
		if r.MaxBody != 0 {
			t.Errorf("%s sets its own body limit", r.Pattern)
		}
	}
	jobs := m.Jobs(c)
	if len(jobs) != 1 || jobs[0].Name != ai.JobName || jobs[0].Every != ai.PurgeEvery {
		t.Fatalf("jobs %+v", jobs)
	}
	if err := reg.Add(ai.Action{}); err != ai.ErrClosed && err != ai.ErrBadAction {
		t.Fatalf("Add after Jobs: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.Start(ctx, c) // no service: nothing runs
	cancel()
}

// An endpoint that is not loopback, or a model with another sha256, stops
// start-up.
func TestAIModuleRefusesAtStart(t *testing.T) {
	pinned := strings.Repeat("ab", 32)
	for _, ep := range []string{"http://10.0.0.7:8080", "http://localhost:8080", "http://example.invalid"} {
		c := aiContext(map[string]string{"NEWMILL_M_AI_ENDPOINT": ep, "NEWMILL_M_AI_MODEL_SHA256": pinned})
		if err := AIModule().Data(c); err == nil {
			t.Errorf("%s accepted", ep)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "sha256:" + strings.Repeat("cd", 32)}}})
	}))
	defer srv.Close()
	c := aiContext(map[string]string{"NEWMILL_M_AI_ENDPOINT": srv.URL, "NEWMILL_M_AI_MODEL_SHA256": pinned})
	if err := AIModule().Data(c); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("hash mismatch: %v", err)
	}
	c = aiContext(map[string]string{"NEWMILL_M_AI_ENDPOINT": srv.URL, "NEWMILL_M_AI_MODEL_SHA256": strings.Repeat("cd", 32)})
	if err := AIModule().Data(c); err != nil {
		t.Fatalf("matching model: %v", err)
	}
	// A key variable outside the module's own names is refused.
	c = aiContext(map[string]string{"NEWMILL_M_AI_ENDPOINT": srv.URL, "NEWMILL_M_AI_MODEL_SHA256": strings.Repeat("cd", 32),
		"NEWMILL_M_AI_KEY_ENV": "NEWMILL_FIELD_KEY"})
	if err := AIModule().Data(c); err == nil {
		t.Fatal("a core key name accepted")
	}
}
