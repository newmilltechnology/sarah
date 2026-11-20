package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/identity/session"
)

// A module route may hold a long response open (telehealth's event stream)
// by clearing its write deadline through http.ResponseController. This
// checks that the controller still reaches the connection through the
// sign-in chain: if a future wrapper of the ResponseWriter has no Unwrap,
// the stream would be cut at the server's WriteTimeout and this test fails.
// The server here uses a 1-second WriteTimeout in place of the real 10
// seconds, so the test runs fast; the mechanism is the same.
func TestModuleRouteCanOutliveWriteTimeout(t *testing.T) {
	const writeTimeout = time.Second
	f := newFixture(t)
	stream := func(clear bool) func(w http.ResponseWriter, r *http.Request, a authz.Actor) {
		return func(w http.ResponseWriter, r *http.Request, a authz.Actor) {
			rc := http.NewResponseController(w)
			if clear {
				if err := rc.SetWriteDeadline(time.Time{}); err != nil {
					http.Error(w, "no deadline control", http.StatusInternalServerError)
					return
				}
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "event: one\n\n")
			_ = rc.Flush()
			time.Sleep(writeTimeout + 500*time.Millisecond)
			_, _ = io.WriteString(w, "event: two\n\n")
			_ = rc.Flush()
		}
	}
	f.handler = New(Deps{
		Users: f.users, Sessions: session.NewManager(f.sessions, f.clock.Now),
		Audit: audit.NewWriter(f.auditStore), Tenants: f.tenants, FieldKey: f.fieldKey, Clock: f.clock.Now,
		Data: DataDeps{Modules: []ModuleRoute{
			{Pattern: "GET /v1/synthmodule/stream", Handler: stream(true)},
			{Pattern: "GET /v1/synthmodule/capped", Handler: stream(false)},
		}},
	})
	tok := loginVerified(t, f, tenantID, adminEmail)

	srv := httptest.NewUnstartedServer(f.handler)
	srv.Config.WriteTimeout = writeTimeout
	srv.Start()
	defer srv.Close()

	get := func(path string) string {
		req, err := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d", resp.StatusCode)
		}
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	if got := get("/v1/synthmodule/stream"); !strings.Contains(got, "event: two") {
		t.Fatalf("the stream was cut at the write timeout: %q", got)
	}
	// The control: without clearing the deadline the second event is lost,
	// so the check above means something.
	if got := get("/v1/synthmodule/capped"); strings.Contains(got, "event: two") {
		t.Fatal("the write timeout did not apply; the test proves nothing")
	}
}
