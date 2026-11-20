package portalweb

import (
	"errors"
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func ok() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("SYNTH ok")) })
}

func get(s http.Handler, path, ip string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.RemoteAddr = ip + ":40000"
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func TestPolicyHeaders(t *testing.T) {
	cases := []struct {
		p          Policy
		csp, perms string
	}{
		{Policy{}, "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'",
			"camera=(), microphone=(), geolocation=()"},
		{Policy{ScriptSelf: true, ConnectSelf: true, Camera: true, Microphone: true},
			"default-src 'none'; style-src 'self'; img-src 'self'; script-src 'self'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'",
			"camera=(self), microphone=(self), geolocation=()"},
		{Policy{ScriptSelf: true}, "default-src 'none'; style-src 'self'; img-src 'self'; script-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'",
			"camera=(), microphone=(), geolocation=()"},
		{Policy{Camera: true}, "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'",
			"camera=(self), microphone=(), geolocation=()"},
		{Policy{Geolocation: true}, "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'",
			"camera=(), microphone=(), geolocation=(self)"},
	}
	for i, c := range cases {
		s := NewServer(nil)
		if err := s.Mount(Section{Prefix: "/portal/x/", Handler: ok(), Policy: c.p}); err != nil {
			t.Fatal(err)
		}
		h := get(s, "/portal/x/y", "192.0.2.1").Header()
		if got := h.Get("Content-Security-Policy"); got != c.csp {
			t.Errorf("case %d csp %q", i, got)
		}
		if strings.Contains(h.Get("Content-Security-Policy"), "unsafe-inline") {
			t.Errorf("case %d allows inline", i)
		}
		if got := h.Get("Permissions-Policy"); got != c.perms {
			t.Errorf("case %d perms %q", i, got)
		}
		for k, v := range map[string]string{"Cache-Control": "no-store", "Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff"} {
			if h.Get(k) != v {
				t.Errorf("case %d %s = %q", i, k, h.Get(k))
			}
		}
	}
}

func TestMountPrefixRules(t *testing.T) {
	s := NewServer(nil)
	if err := s.Mount(Section{Prefix: "/portal/intake/", Handler: ok()}); err != nil {
		t.Fatal(err)
	}
	bad := map[string]error{
		"/portal/":            ErrBadPrefix,
		"/portal":             ErrBadPrefix,
		"/other/":             ErrBadPrefix,
		"/portal/x":           ErrBadPrefix,
		"/portal/../x/":       ErrBadPrefix,
		"/portal//x/":         ErrBadPrefix,
		"/portal/X/":          ErrBadPrefix,
		"/portal/static/":     ErrBadPrefix,
		"/portal/static/x/":   ErrBadPrefix,
		"/portal/intake/":     ErrOverlap,
		"/portal/intake/sub/": ErrOverlap,
	}
	for p, want := range bad {
		if err := s.Mount(Section{Prefix: p, Handler: ok()}); !errors.Is(err, want) {
			t.Errorf("%s: %v", p, err)
		}
	}
	if err := s.Mount(Section{Prefix: "/portal/book/"}); !errors.Is(err, ErrNoHandler) {
		t.Errorf("nil handler: %v", err)
	}
	// The telehealth prefix is reserved for that module, which may mount it.
	if err := s.Mount(Section{Prefix: VisitPrefix, Handler: ok()}); err != nil {
		t.Errorf("visit: %v", err)
	}
	s2 := NewServer(nil)
	_ = s2.Mount(Section{Prefix: "/portal/a/b/", Handler: ok()})
	if err := s2.Mount(Section{Prefix: "/portal/a/", Handler: ok()}); !errors.Is(err, ErrOverlap) {
		t.Errorf("parent of mounted: %v", err)
	}
}

func TestRoutingAndNotFound(t *testing.T) {
	s := NewServer(nil)
	_ = s.Mount(Section{Prefix: "/portal/intake/", Handler: ok()})
	if w := get(s, "/portal/intake/abc", "192.0.2.1"); w.Code != 200 || w.Body.String() != "SYNTH ok" {
		t.Fatalf("section: %d", w.Code)
	}
	for _, p := range []string{"/portal/", "/portal/intakex", "/portal/visit/x", "/", "/api/clients"} {
		w := get(s, p, "192.0.2.1")
		if w.Code != http.StatusNotFound || w.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	w := get(s, "/portal/static/portal.css", "192.0.2.1")
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("stylesheet: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	if w.Header().Get("Content-Security-Policy") == "" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("stylesheet headers")
	}
	if w := get(s, "/portal/static/../templates/shell.html", "192.0.2.1"); w.Code == 200 {
		t.Fatal("template served")
	}
	r := httptest.NewRequest(http.MethodPost, "/portal/static/portal.css", nil)
	rw := httptest.NewRecorder()
	s.ServeHTTP(rw, r)
	if rw.Code != http.StatusMethodNotAllowed {
		t.Fatalf("post to static: %d", rw.Code)
	}
}

func TestRateLimitPerIPAndSection(t *testing.T) {
	c := &testClock{now: time.Date(2026, 11, 20, 10, 0, 5, 0, time.UTC)}
	s := NewServer(c.Now)
	_ = s.Mount(Section{Prefix: "/portal/a/", Handler: ok(), Policy: Policy{RatePerMinutePerIP: 3}})
	_ = s.Mount(Section{Prefix: "/portal/b/", Handler: ok()})
	for i := 0; i < 3; i++ {
		if w := get(s, "/portal/a/x", "192.0.2.1"); w.Code != 200 {
			t.Fatalf("request %d: %d", i, w.Code)
		}
	}
	w := get(s, "/portal/a/x", "192.0.2.1")
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("over limit: %d", w.Code)
	}
	if w := get(s, "/portal/a/x", "192.0.2.2"); w.Code != 200 {
		t.Fatal("another address limited")
	}
	if w := get(s, "/portal/b/x", "192.0.2.1"); w.Code != 200 {
		t.Fatal("another section limited")
	}
	c.Advance(time.Minute)
	if w := get(s, "/portal/a/x", "192.0.2.1"); w.Code != 200 {
		t.Fatal("limit did not reset")
	}
	// Default limit.
	for i := 0; i < DefaultRatePerMinutePerIP; i++ {
		get(s, "/portal/b/x", "192.0.2.9")
	}
	if w := get(s, "/portal/b/x", "192.0.2.9"); w.Code != http.StatusTooManyRequests {
		t.Fatal("default limit not applied")
	}
}

func TestForwardedHeaderIgnored(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/portal/a/", nil)
	r.RemoteAddr = "192.0.2.7:1234"
	r.Header.Set("X-Forwarded-For", "198.51.100.1")
	if ClientIP(r) != "192.0.2.7" {
		t.Fatal("forwarded header trusted")
	}
}

func TestRenderShell(t *testing.T) {
	w := httptest.NewRecorder()
	err := RenderShell(w, ShellPage{Title: "SYNTH <title>", Main: template.HTML("<p>SYNTH body</p>"), Scripts: []string{"/portal/visit/app.js"}})
	if err != nil {
		t.Fatal(err)
	}
	body := w.Body.String()
	for _, want := range []string{"<title>SYNTH &lt;title&gt;</title>", "<p>SYNTH body</p>", `<script src="/portal/visit/app.js" defer></script>`, `href="/portal/static/portal.css"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(strings.ToLower(body), "new mill") {
		t.Fatal("shell carries New Mill branding")
	}
	if strings.Contains(body, "<script>") || strings.Contains(body, "http://") || strings.Contains(body, "https://") {
		t.Fatal("inline script or outside resource in shell")
	}
	for _, bad := range []string{"https://cdn.example.invalid/x.js", "//cdn.example.invalid/x.js", "javascript:alert(1)", "x.js"} {
		if err := RenderShell(httptest.NewRecorder(), ShellPage{Scripts: []string{bad}}); !errors.Is(err, ErrBadScript) {
			t.Errorf("script %q accepted", bad)
		}
	}
}

func TestLimiterBoundsKeys(t *testing.T) {
	c := &testClock{now: time.Unix(0, 0)}
	l := NewLimiter(1, c.Now)
	if !l.Allow("a") || l.Allow("a") || !l.Allow("b") {
		t.Fatal("limiter counts")
	}
	c.Advance(time.Minute)
	if !l.Allow("a") {
		t.Fatal("window did not turn")
	}
}
