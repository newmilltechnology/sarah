package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"newmill-platform/assets"
	"newmill-platform/internal/modules/clientrecord/clientfixtures"
)

const wantPolicy = "default-src 'none'; img-src 'self'; style-src 'self'"

const bedstoneTitle = "<title>Bedstone - preview (synthetic data)</title>"

const productLine = `<div class="product">Bedstone</div>`

const lockupPicture = `<picture><source media="(prefers-color-scheme: light)" srcset="/brand/lockup.svg"><img class="lockup" src="/brand/lockup-reverse.svg" alt="New Mill"></picture>`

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

func tableRows(body string) []string {
	start := strings.Index(body, "<tbody>")
	end := strings.Index(body, "</tbody>")
	if start < 0 || end < start {
		return nil
	}
	seg := body[start+len("<tbody>") : end]
	var rows []string
	for _, part := range strings.Split(seg, "</tr>") {
		i := strings.Index(part, "<tr>")
		if i < 0 {
			continue
		}
		rows = append(rows, part[i+len("<tr>"):])
	}
	return rows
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
	for _, bad := range []string{"http://", "https://", "<script"} {
		if strings.Contains(body, bad) {
			t.Fatalf("page contains forbidden %q", bad)
		}
	}
}

func TestWorkshopCSS(t *testing.T) {
	rec := serve(newHandler(nil), http.MethodGet, "/ui/workshop.css")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /ui/workshop.css status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/css; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/css; charset=utf-8", got)
	}
	body := rec.Body.String()
	colours := []string{"#141414", "#CDA24E", "#F2EEE6", "#1F1D1A", "#3A1E1A"}
	for _, colour := range colours {
		if !strings.Contains(body, colour) {
			t.Fatalf("stylesheet lacks brand colour %q", colour)
		}
	}
	allowed := make(map[string]bool, len(colours))
	for _, colour := range colours {
		allowed[strings.ToLower(colour)] = true
	}
	for _, found := range regexp.MustCompile(`#[0-9A-Fa-f]{3,8}`).FindAllString(body, -1) {
		if !allowed[strings.ToLower(found)] {
			t.Fatalf("stylesheet uses colour %q outside the New Mill five", found)
		}
	}
	for _, line := range strings.Split(body, "\n") {
		if strings.Contains(line, "var(--nm-red-brown)") {
			if !strings.HasPrefix(strings.TrimLeft(line, " "), "background:") {
				t.Fatalf("red-brown used outside a background line: %q", line)
			}
		}
	}
	// "white-space" is a layout property, not the colour.
	cssText := strings.ReplaceAll(body, "white-space", "")
	for _, bad := range []string{"url(", "@import", "white", "#B38B3A"} {
		if strings.Contains(cssText, bad) {
			t.Fatalf("stylesheet contains forbidden %q", bad)
		}
	}
	if regexp.MustCompile(`(?i)\brgb`).MatchString(body) {
		t.Fatal("stylesheet contains an rgb colour")
	}
	if !strings.Contains(body, "@media (prefers-color-scheme: light)") {
		t.Fatal("stylesheet lacks the Lite prefers-color-scheme media query")
	}
}

func TestBedstoneIndexBranding(t *testing.T) {
	body := serve(newHandler(nil), http.MethodGet, "/").Body.String()
	if strings.Count(body, bedstoneTitle) != 1 {
		t.Fatalf("title appears %d times, want exactly 1", strings.Count(body, bedstoneTitle))
	}
	if strings.Count(body, productLine) != 1 {
		t.Fatalf("product line appears %d times, want exactly 1", strings.Count(body, productLine))
	}
	if strings.Contains(body, "New Mill -") {
		t.Fatal("page still contains the old New Mill product wording")
	}
	if strings.Count(body, lockupPicture) != 1 {
		t.Fatalf("lockup picture appears %d times, want exactly 1", strings.Count(body, lockupPicture))
	}
}

func TestPageLinksWorkshopStylesheet(t *testing.T) {
	body := serve(newHandler(nil), http.MethodGet, "/").Body.String()
	if !strings.Contains(body, `href="/ui/workshop.css"`) {
		t.Fatal("page does not link /ui/workshop.css")
	}
	if strings.Contains(body, "<style") {
		t.Fatal("page contains a <style element")
	}
	if strings.Contains(body, "style=") {
		t.Fatal("page contains a style= attribute")
	}
	if !strings.Contains(body, "/brand/lockup-reverse.svg") {
		t.Fatal("page does not show /brand/lockup-reverse.svg")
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

func TestLockupReverseSVG(t *testing.T) {
	rec := serve(newHandler(nil), http.MethodGet, "/brand/lockup-reverse.svg")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /brand/lockup-reverse.svg status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "image/svg+xml" {
		t.Fatalf("Content-Type = %q, want image/svg+xml", got)
	}
	if !bytes.Equal(rec.Body.Bytes(), assets.LockupReverseSVG) {
		t.Fatal("served SVG bytes differ from assets.LockupReverseSVG")
	}
}

func TestStatusCards(t *testing.T) {
	recs := clientfixtures.Generate(1, 25, "SYNTH-tenant-preview")
	active, discharged, archived := 0, 0, 0
	for _, r := range recs {
		switch r.Status {
		case "active":
			active++
		case "discharged":
			discharged++
		case "archived":
			archived++
		}
	}
	body := serve(newHandler(recs), http.MethodGet, "/").Body.String()
	for _, want := range []string{
		fmt.Sprintf(`<div class="card"><b>%d</b>active</div>`, active),
		fmt.Sprintf(`<div class="card"><b>%d</b>discharged</div>`, discharged),
		fmt.Sprintf(`<div class="card"><b>%d</b>archived</div>`, archived),
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("status card missing: %s", want)
		}
	}
}

func TestTablePills(t *testing.T) {
	recs := clientfixtures.Generate(2, 12, "SYNTH-tenant-preview")
	body := serve(newHandler(recs), http.MethodGet, "/").Body.String()
	rows := tableRows(body)
	if len(rows) != len(recs) {
		t.Fatalf("table rows = %d, want %d", len(rows), len(recs))
	}
	for i, r := range recs {
		row := rows[i]
		if strings.Count(row, `class="pill`) != 1 {
			t.Fatalf("row %d has %d pills, want exactly 1", i, strings.Count(row, `class="pill`))
		}
		if !strings.Contains(row, `<span class="pill `+r.Status+`">`) {
			t.Fatalf("row %d pill class is not %q", i, r.Status)
		}
	}
}

func TestGivenNameOnce(t *testing.T) {
	recs := clientfixtures.Generate(3, 12, "SYNTH-tenant-preview")
	body := serve(newHandler(recs), http.MethodGet, "/").Body.String()
	rows := tableRows(body)
	if len(rows) != len(recs) {
		t.Fatalf("table rows = %d, want %d", len(rows), len(recs))
	}
	for i, r := range recs {
		if n := strings.Count(rows[i], r.PreferredName); n != 1 {
			t.Fatalf("row %d shows given name %q %d times, want 1", i, r.PreferredName, n)
		}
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
		{http.MethodGet, "/ui/workshop.css", http.StatusOK},
		{http.MethodGet, "/brand/lockup-reverse.svg", http.StatusOK},
		{http.MethodGet, "/nope", http.StatusNotFound},
		{http.MethodPost, "/", http.StatusMethodNotAllowed},
		{http.MethodPost, "/ui/workshop.css", http.StatusMethodNotAllowed},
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
	if strings.Contains(body, "SYNTH-<b>") {
		t.Fatal("raw SYNTH-<b> appeared in page")
	}
}
