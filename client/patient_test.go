package main

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"newmill-platform/internal/modules/clientrecord/clientfixtures"
)

func patientBody(t *testing.T, recs []clientfixtures.Record, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	return serve(newHandler(recs), method, path)
}

func h1Content(body string) string {
	start := strings.Index(body, "<h1>")
	end := strings.Index(body, "</h1>")
	if start < 0 || end < start {
		return ""
	}
	return body[start+len("<h1>") : end]
}

func TestPatientPage(t *testing.T) {
	recs := clientfixtures.Generate(1, 8, "SYNTH-tenant-preview")
	r := recs[0]
	display := r.PreferredName
	if display == "" {
		display = r.LegalName
	}
	rec := patientBody(t, recs, http.MethodGet, "/clients/"+r.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /clients/%s status = %d, want 200", r.ID, rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/html; charset=utf-8", got)
	}
	body := rec.Body.String()

	crumbs := `<div class="crumbs"><a href="/">Clients</a> / ` + display + `</div>`
	if !strings.Contains(body, crumbs) {
		t.Fatalf("patient page lacks crumbs %q", crumbs)
	}
	h1 := h1Content(body)
	if n := strings.Count(h1, display); n != 1 {
		t.Fatalf("h1 shows display name %q %d times, want 1", display, n)
	}
	wantPill := `<span class="pill ` + r.Status + `">` + r.Status + `</span>`
	if !strings.Contains(h1, wantPill) {
		t.Fatalf("h1 status pill = %q, want %q", h1, wantPill)
	}
	if n := strings.Count(body, `<section class="panel">`); n != 5 {
		t.Fatalf("patient page has %d panels, want 5", n)
	}
	for _, want := range []string{
		`<div class="panels">`,
		`<h2>Details</h2>`,
		`<h2>Contact</h2>`,
		`<h2>Appointments</h2>`,
		`<h2>Intake</h2>`,
		`<h2>Documents</h2>`,
		`<dl class="details">`,
		`<p class="empty">Nothing here yet.</p>`,
		r.LegalName,
		r.PreferredName,
		r.DateOfBirth.Format("2006-01-02"),
		strings.TrimPrefix(r.Phone, "+"),
		r.Email,
		r.AddressLine1,
		r.City,
		r.Region,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("patient page missing %q", want)
		}
	}
	if n := strings.Count(body, `<p class="empty">Nothing here yet.</p>`); n != 3 {
		t.Fatalf("empty panels = %d, want 3", n)
	}
}

func TestPatientNav(t *testing.T) {
	recs := clientfixtures.Generate(2, 8, "SYNTH-tenant-preview")
	body := patientBody(t, recs, http.MethodGet, "/clients/"+recs[0].ID).Body.String()
	if !strings.Contains(body, `<a class="nav on" href="/">Clients</a>`) {
		t.Fatal("patient page does not mark Clients as current")
	}
	if strings.Contains(body, `<a class="nav on" href="/schedule">Schedule</a>`) {
		t.Fatal("patient page marks Schedule as current")
	}
	if !strings.Contains(body, `<a class="nav" href="/schedule">Schedule</a>`) {
		t.Fatal("patient page lacks a plain Schedule nav link")
	}
}

func TestPatientBranding(t *testing.T) {
	recs := clientfixtures.Generate(3, 8, "SYNTH-tenant-preview")
	body := patientBody(t, recs, http.MethodGet, "/clients/"+recs[0].ID).Body.String()
	if n := strings.Count(body, bedstoneTitle); n != 1 {
		t.Fatalf("title appears %d times, want exactly 1", n)
	}
	if n := strings.Count(body, productLine); n != 1 {
		t.Fatalf("product line appears %d times, want exactly 1", n)
	}
	if n := strings.Count(body, clientfixtures.HeaderLine); n != 1 {
		t.Fatalf("banner appears %d times, want exactly 1", n)
	}
}

func TestPatientNotFound(t *testing.T) {
	recs := clientfixtures.Generate(4, 8, "SYNTH-tenant-preview")
	h := newHandler(recs)
	for _, path := range []string{
		"/clients/11111111-1111-4111-8111-111111111111",
		"/clients/",
		"/clients/" + recs[0].ID + "/extra",
	} {
		rec := serve(h, http.MethodGet, path)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want 404", path, rec.Code)
		}
	}
}

func TestPatientMethodNotAllowed(t *testing.T) {
	recs := clientfixtures.Generate(5, 8, "SYNTH-tenant-preview")
	rec := serve(newHandler(recs), http.MethodPost, "/clients/"+recs[0].ID)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /clients/%s status = %d, want 405", recs[0].ID, rec.Code)
	}
}

func TestPatientSecurityHeaders(t *testing.T) {
	recs := clientfixtures.Generate(6, 8, "SYNTH-tenant-preview")
	h := newHandler(recs)
	for _, tc := range []struct {
		method string
		path   string
		code   int
	}{
		{http.MethodGet, "/clients/" + recs[0].ID, http.StatusOK},
		{http.MethodHead, "/clients/" + recs[0].ID, http.StatusOK},
		{http.MethodGet, "/clients/nope", http.StatusNotFound},
		{http.MethodGet, "/clients/", http.StatusNotFound},
		{http.MethodGet, "/clients/" + recs[0].ID + "/extra", http.StatusNotFound},
		{http.MethodPost, "/clients/" + recs[0].ID, http.StatusMethodNotAllowed},
	} {
		rec := serve(h, tc.method, tc.path)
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

func TestPatientHeadNoBody(t *testing.T) {
	recs := clientfixtures.Generate(7, 8, "SYNTH-tenant-preview")
	rec := serve(newHandler(recs), http.MethodHead, "/clients/"+recs[0].ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("HEAD body length = %d, want 0", rec.Body.Len())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Fatalf("HEAD Content-Type = %q, want text/html; charset=utf-8", got)
	}
}

func TestPatientEscapedName(t *testing.T) {
	recs := []clientfixtures.Record{{
		ID:            "11111111-1111-4111-8111-111111111111",
		TenantID:      "SYNTH-tenant-preview",
		LegalName:     "SYNTH-<b> &amp; Co",
		PreferredName: "P <q> & r",
		Status:        "active",
		Synthetic:     true,
	}}
	rec := serve(newHandler(recs), http.MethodGet, "/clients/"+recs[0].ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "P &lt;q&gt; &amp; r") {
		t.Fatal("expected escaped display name P &lt;q&gt; &amp; r in patient page")
	}
	if strings.Contains(body, "P <q> & r") {
		t.Fatal("raw display name appeared in patient page")
	}
}

func TestPatientNoStyleOrScript(t *testing.T) {
	recs := clientfixtures.Generate(8, 8, "SYNTH-tenant-preview")
	body := patientBody(t, recs, http.MethodGet, "/clients/"+recs[0].ID).Body.String()
	for _, bad := range []string{"<script", "style=", "<style"} {
		if strings.Contains(body, bad) {
			t.Fatalf("patient page contains forbidden %q", bad)
		}
	}
	for _, colour := range []string{"#141414", "#CDA24E", "#F2EEE6", "#1F1D1A", "#3A1E1A"} {
		if strings.Contains(body, colour) {
			t.Fatalf("patient page carries brand colour %q", colour)
		}
	}
	if regexp.MustCompile(`#[0-9A-Fa-f]{3,8}`).MatchString(body) {
		t.Fatal("patient page carries an inline hex colour")
	}
	if regexp.MustCompile(`(?i)\brgb`).MatchString(body) {
		t.Fatal("patient page carries an rgb colour")
	}
}

func TestClientsPageLinksNames(t *testing.T) {
	recs := clientfixtures.Generate(9, 12, "SYNTH-tenant-preview")
	body := serve(newHandler(recs), http.MethodGet, "/").Body.String()
	for _, r := range recs {
		want := `<td class="name"><a href="/clients/` + r.ID + `">` + r.LegalName + `</a></td>`
		if !strings.Contains(body, want) {
			t.Fatalf("clients page does not link %q to /clients/%s", r.LegalName, r.ID)
		}
	}
}
