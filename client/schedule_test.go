package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"newmill-platform/internal/modules/clientrecord/clientfixtures"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/schedfixtures"
)

func activeIDs(recs []clientfixtures.Record) []string {
	ids := make([]string, 0, len(recs))
	for _, r := range recs {
		if r.Status == "active" {
			ids = append(ids, r.ID)
		}
	}
	return ids
}

func previewAppointments(recs []clientfixtures.Record) []scheduling.Appointment {
	return schedfixtures.Day(1, "SYNTH-tenant-preview", previewClinicianID, previewDay, activeIDs(recs))
}

func TestSchedulePage(t *testing.T) {
	recs := clientfixtures.Generate(1, 25, "SYNTH-tenant-preview")
	rec := serve(newHandler(recs), http.MethodGet, "/schedule")

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /schedule status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/html; charset=utf-8", got)
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != wantPolicy {
		t.Fatalf("CSP = %q, want %q", got, wantPolicy)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}

	body := rec.Body.String()
	if !strings.Contains(body, `href="/ui/workshop.css"`) {
		t.Fatal("schedule page does not link /ui/workshop.css")
	}
	if strings.Count(body, schedfixtures.HeaderLine) != 1 {
		t.Fatalf("schedule HeaderLine appears %d times, want exactly 1", strings.Count(body, schedfixtures.HeaderLine))
	}
	if !strings.Contains(body, "<h1>Schedule</h1>") {
		t.Fatal("schedule page lacks the Schedule heading")
	}
	if !strings.Contains(body, "Monday 9 November 2026, times in UTC, SYNTH clinician") {
		t.Fatal("schedule page lacks the day and clinician line")
	}
	if strings.Count(body, bedstoneTitle) != 1 {
		t.Fatalf("schedule title appears %d times, want exactly 1", strings.Count(body, bedstoneTitle))
	}
	if strings.Count(body, productLine) != 1 {
		t.Fatalf("schedule product line appears %d times, want exactly 1", strings.Count(body, productLine))
	}
}

func TestScheduleNav(t *testing.T) {
	recs := clientfixtures.Generate(1, 25, "SYNTH-tenant-preview")
	h := newHandler(recs)

	schedule := serve(h, http.MethodGet, "/schedule").Body.String()
	if !strings.Contains(schedule, `<a class="nav on" href="/schedule">Schedule</a>`) {
		t.Fatal("schedule page does not mark Schedule as the current nav link")
	}
	if strings.Contains(schedule, `<a class="nav on" href="/">Clients</a>`) {
		t.Fatal("schedule page marks Clients as current")
	}
	if !strings.Contains(schedule, `<a class="nav" href="/">Clients</a>`) {
		t.Fatal("schedule page lacks a plain Clients nav link")
	}
	if !strings.Contains(schedule, `<span class="nav">Notes</span>`) {
		t.Fatal("schedule page lacks the Notes nav span")
	}

	clients := serve(h, http.MethodGet, "/").Body.String()
	if !strings.Contains(clients, `<a class="nav on" href="/">Clients</a>`) {
		t.Fatal("clients page does not mark Clients as the current nav link")
	}
	if strings.Contains(clients, `<a class="nav on" href="/schedule">Schedule</a>`) {
		t.Fatal("clients page marks Schedule as current")
	}
	if !strings.Contains(clients, `<a class="nav" href="/schedule">Schedule</a>`) {
		t.Fatal("clients page lacks a plain Schedule nav link")
	}
}

func TestScheduleRows(t *testing.T) {
	recs := clientfixtures.Generate(1, 25, "SYNTH-tenant-preview")
	appointments := previewAppointments(recs)
	body := serve(newHandler(recs), http.MethodGet, "/schedule").Body.String()
	rows := tableRows(body)

	if len(rows) != len(appointments) {
		t.Fatalf("table rows = %d, want %d appointments", len(rows), len(appointments))
	}
	for i, a := range appointments {
		wantTime := a.Start.Format("15:04") + "-" + a.End.Format("15:04")
		if !strings.Contains(rows[i], "<td>"+wantTime+"</td>") {
			t.Fatalf("row %d time = %q, want %q", i, rows[i], wantTime)
		}
		status := string(a.Status)
		wantPill := `<span class="pill ` + status + `">` + strings.ReplaceAll(status, "_", " ") + `</span>`
		if !strings.Contains(rows[i], wantPill) {
			t.Fatalf("row %d pill = %q, want %q", i, rows[i], wantPill)
		}
	}
}

func TestScheduleStatusText(t *testing.T) {
	recs := clientfixtures.Generate(1, 25, "SYNTH-tenant-preview")
	appointments := previewAppointments(recs)
	late := 0
	for _, a := range appointments {
		if a.Status == scheduling.LateCancelled {
			late++
		}
	}
	body := serve(newHandler(recs), http.MethodGet, "/schedule").Body.String()

	if !strings.Contains(body, "late cancelled") {
		t.Fatal("schedule page does not show the words late cancelled")
	}
	if strings.Count(body, "late_cancelled") != late {
		t.Fatalf("late_cancelled appears %d times, want exactly %d", strings.Count(body, "late_cancelled"), late)
	}
	if strings.Count(body, `class="pill late_cancelled"`) != late {
		t.Fatalf("late_cancelled class appears %d times, want %d", strings.Count(body, `class="pill late_cancelled"`), late)
	}
}

func TestScheduleCards(t *testing.T) {
	recs := clientfixtures.Generate(1, 25, "SYNTH-tenant-preview")
	appointments := previewAppointments(recs)
	bookedConfirmed, attended, cancelledNoShow := 0, 0, 0
	for _, a := range appointments {
		switch a.Status {
		case scheduling.Booked, scheduling.Confirmed:
			bookedConfirmed++
		case scheduling.Attended:
			attended++
		case scheduling.Cancelled, scheduling.LateCancelled, scheduling.NoShow:
			cancelledNoShow++
		}
	}

	body := serve(newHandler(recs), http.MethodGet, "/schedule").Body.String()
	for _, want := range []string{
		fmt.Sprintf(`<div class="card"><b>%d</b>booked or confirmed</div>`, bookedConfirmed),
		fmt.Sprintf(`<div class="card"><b>%d</b>attended</div>`, attended),
		fmt.Sprintf(`<div class="card"><b>%d</b>cancelled or no-show</div>`, cancelledNoShow),
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("schedule card missing: %s", want)
		}
	}
}

func TestScheduleNoClientDetails(t *testing.T) {
	recs := clientfixtures.Generate(1, 25, "SYNTH-tenant-preview")
	body := serve(newHandler(recs), http.MethodGet, "/schedule").Body.String()

	for _, r := range recs {
		if strings.Contains(body, r.ID) {
			t.Fatalf("schedule page contains client ID %q", r.ID)
		}
		if strings.Contains(body, r.Phone) {
			t.Fatalf("schedule page contains client phone %q", r.Phone)
		}
		if strings.Contains(body, r.Email) {
			t.Fatalf("schedule page contains client email %q", r.Email)
		}
	}
}

func TestScheduleEscapedClientName(t *testing.T) {
	recs := []clientfixtures.Record{{
		ID:            "11111111-1111-4111-8111-111111111111",
		TenantID:      "SYNTH-tenant-preview",
		LegalName:     "SYNTH-<b>",
		PreferredName: "SYNTH-P",
		Status:        "active",
		Phone:         "+1-555-555-0100",
		Email:         "synth.p.0@example.com",
		Synthetic:     true,
	}}
	rec := serve(newHandler(recs), http.MethodGet, "/schedule")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /schedule status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "SYNTH-&lt;b&gt;") {
		t.Fatal("expected escaped name SYNTH-&lt;b&gt; in schedule page")
	}
	if strings.Contains(body, "SYNTH-<b>") {
		t.Fatal("raw SYNTH-<b> appeared in schedule page")
	}
}

func TestScheduleMethodNotAllowed(t *testing.T) {
	rec := serve(newHandler(nil), http.MethodPost, "/schedule")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /schedule status = %d, want 405", rec.Code)
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != wantPolicy {
		t.Fatalf("POST /schedule CSP = %q, want %q", got, wantPolicy)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("POST /schedule X-Content-Type-Options = %q, want nosniff", got)
	}
}

func TestScheduleNoScriptOrStyle(t *testing.T) {
	body := serve(newHandler(nil), http.MethodGet, "/schedule").Body.String()
	for _, bad := range []string{"<script", "style=", "<style"} {
		if strings.Contains(body, bad) {
			t.Fatalf("schedule page contains forbidden %q", bad)
		}
	}
}
