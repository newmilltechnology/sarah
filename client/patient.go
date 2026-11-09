package main

import (
	"bytes"
	"html/template"
	"net/http"
	"strings"

	"newmill-platform/internal/modules/clientrecord/clientfixtures"
)

const patientTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Bedstone - preview (synthetic data)</title>
<link rel="stylesheet" href="/ui/workshop.css">
</head>
<body>
{{template "sidebar" .}}
<div class="work">
  <div class="banner">{{.HeaderLine}}</div>
  <main>
    <div class="crumbs"><a href="/">Clients</a> / {{.DisplayName}}</div>
    <h1>{{.DisplayName}}<span class="pill {{.Status}}">{{.Status}}</span></h1>
    <div class="panels">
      <section class="panel">
        <h2>Details</h2>
        <dl class="details">
          <dt>Legal name</dt><dd>{{.LegalName}}</dd>
          <dt>Preferred name</dt><dd>{{.PreferredName}}</dd>
          <dt>Date of birth</dt><dd>{{.DateOfBirth}}</dd>
          <dt>Status</dt><dd>{{.Status}}</dd>
        </dl>
      </section>
      <section class="panel">
        <h2>Contact</h2>
        <dl class="details">
          <dt>Phone</dt><dd>{{.Phone}}</dd>
          <dt>Email</dt><dd>{{.Email}}</dd>
          <dt>Address</dt><dd>{{.Address}}</dd>
          <dt>City</dt><dd>{{.City}}</dd>
          <dt>Region</dt><dd>{{.Region}}</dd>
        </dl>
      </section>
      <section class="panel">
        <h2>Appointments</h2>
        <p class="empty">Nothing here yet.</p>
      </section>
      <section class="panel">
        <h2>Intake</h2>
        <p class="empty">Nothing here yet.</p>
      </section>
      <section class="panel">
        <h2>Documents</h2>
        <p class="empty">Nothing here yet.</p>
      </section>
    </div>
  </main>
</div>
</body>
</html>
`

type patientData struct {
	HeaderLine    string
	SchedulePage  bool
	SignedInName  string
	DisplayName   string
	Status        string
	LegalName     string
	PreferredName string
	DateOfBirth   string
	Phone         string
	Email         string
	Address       string
	City          string
	Region        string
}

type patientHandler struct {
	tmpl *template.Template
	byID map[string]clientfixtures.Record
}

func newPatientHandler(recs []clientfixtures.Record) *patientHandler {
	byID := make(map[string]clientfixtures.Record, len(recs))
	for _, r := range recs {
		byID[r.ID] = r
	}
	return &patientHandler{
		tmpl: template.Must(template.New("patient").Parse(sidebarTemplate + patientTemplate)),
		byID: byID,
	}
}

func dash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func patientDataFor(r clientfixtures.Record) patientData {
	display := r.PreferredName
	if strings.TrimSpace(display) == "" {
		display = r.LegalName
	}
	dob := "-"
	if !r.DateOfBirth.IsZero() {
		dob = r.DateOfBirth.Format("2006-01-02")
	}
	return patientData{
		HeaderLine:    clientfixtures.HeaderLine,
		SchedulePage:  false,
		DisplayName:   dash(display),
		Status:        dash(r.Status),
		LegalName:     dash(r.LegalName),
		PreferredName: dash(r.PreferredName),
		DateOfBirth:   dob,
		Phone:         dash(r.Phone),
		Email:         dash(r.Email),
		Address:       dash(r.AddressLine1),
		City:          dash(r.City),
		Region:        dash(r.Region),
	}
}

func (h *patientHandler) lookup(id string) (clientfixtures.Record, bool) {
	if id == "" || strings.Contains(id, "/") {
		return clientfixtures.Record{}, false
	}
	rec, ok := h.byID[id]
	return rec, ok
}

func (h *patientHandler) render(w http.ResponseWriter, r *http.Request, signedInName string) {
	rec, ok := h.lookup(strings.TrimPrefix(r.URL.Path, "/clients/"))
	if !ok {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("not found\n"))
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := patientDataFor(rec)
	data.SignedInName = signedInName
	var buf bytes.Buffer
	if err := h.tmpl.Execute(&buf, data); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(buf.Bytes())
	}
}

func (h *patientHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", securityPolicy)
	w.Header().Set("X-Content-Type-Options", "nosniff")

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusMethodNotAllowed)
		_, _ = w.Write([]byte("method not allowed\n"))
		return
	}

	h.render(w, r, "")
}
