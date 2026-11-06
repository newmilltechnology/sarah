package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"newmill-platform/assets"
	"newmill-platform/internal/modules/clientrecord/clientfixtures"
)

const wantPolicy = "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'"

func serve(h http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func tbodyRows(body string) int {
	start := strings.Index(body, "<tbody>")
	end := strings.Index(body, "</tbody>")
	if start < 0 || end < start {
		return -1
	}
	return strings.Count(body[start:end], "<tr>")
}

func TestIndexPage(t *testing.T) {
	recs := clientfixtures.Generate(1, 25, "SYNTH-tenant-preview")
	h := newHandler(recs)
	rec := serve(h, http.MethodGet, "/")

	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if strings.Count(body, clientfixtures.HeaderLine) != 1 {
		t.Fatalf("HeaderLine appears %d times, want exactly 1", strings.Count(body, clientfixtures.HeaderLine))
	}
	if n := tbodyRows(body); n != 25 {
		t.Fatalf("table body rows = %d, want 25", n)
	}
	for _, r := range recs {
		if !strings.Contains(r.LegalName, "SYNTH") {
			t.Fatalf("legal name %q lacks SYNTH", r.LegalName)
		}
		if !strings.Contains(body, r.LegalName) {
			t.Fatalf("legal name %q missing from page", r.LegalName)
		}
	}
	for _, bad := range []string{"http://", "https://", "<script>"} {
		if strings.Contains(body, bad) {
			t.Fatalf("page contains forbidden %q", bad)
		}
	}
}

func TestLockupSVG(t *testing.T) {
	rec := serve(newHandler(nil), http.MethodGet, "/brand/lockup.svg")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /brand/lockup.svg status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "image/svg+xml" {
		t.Fatalf("Content-Type = %q, want image/svg+xml", got)
	}
	if !bytes.Equal(rec.Body.Bytes(), assets.LockupColorSVG) {
		t.Fatal("served SVG bytes differ from assets.LockupColorSVG")
	}
}

func TestNotFound(t *testing.T) {
	rec := serve(newHandler(nil), http.MethodGet, "/nope")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /nope status = %d, want 404", rec.Code)
	}
}

func TestMethodNotAllowed(t *testing.T) {
	rec := serve(newHandler(nil), http.MethodPost, "/")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST / status = %d, want 405", rec.Code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	for _, tc := range []struct {
		method string
		path   string
		code   int
	}{
		{http.MethodGet, "/", http.StatusOK},
		{http.MethodGet, "/nope", http.StatusNotFound},
		{http.MethodPost, "/", http.StatusMethodNotAllowed},
	} {
		rec := serve(newHandler(nil), tc.method, tc.path)
		if rec.Code != tc.code {
			t.Fatalf("%s %s status = %d, want %d", tc.method, tc.path, rec.Code, tc.code)
		}
		if got := rec.Header().Get("Content-Security-Policy"); got != wantPolicy {
			t.Fatalf("%s %s CSP = %q, want %q", tc.method, tc.path, got, wantPolicy)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("%s %s X-Content-Type-Options = %q, want nosniff", tc.method, tc.path, got)
		}
	}
}

func TestEscapedName(t *testing.T) {
	recs := []clientfixtures.Record{{
		PreferredName: "SYNTH-P",
		LegalName:     "SYNTH-<b>",
		Status:        "active",
		Phone:         "+1-555-555-0100",
		Email:         "synth.p.0@example.com",
	}}
	rec := serve(newHandler(recs), http.MethodGet, "/")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "SYNTH-&lt;b&gt;") {
		t.Fatal("expected escaped name SYNTH-&lt;b&gt; in page")
	}
	if strings.Contains(body, "<b>") {
		t.Fatal("raw <b> appeared in page")
	}
}
