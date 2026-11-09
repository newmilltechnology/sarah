package main

import (
	"bytes"
	_ "embed"
	"html/template"
	"net/http"
	"strings"

	"newmill-platform/assets"
	"newmill-platform/internal/modules/clientrecord/clientfixtures"
)

const securityPolicy = "default-src 'none'; img-src 'self'; style-src 'self'"

//go:embed ui/workshop.css
var workshopCSS []byte

const sidebarTemplate = `{{define "sidebar"}}<aside class="side">
  <picture><source media="(prefers-color-scheme: light)" srcset="/brand/lockup.svg"><img class="lockup" src="/brand/lockup-reverse.svg" alt="New Mill"></picture>
  <div class="product">Bedstone</div>
  <a class="nav{{if not .SchedulePage}} on{{end}}" href="/">Clients</a>
  <a class="nav{{if .SchedulePage}} on{{end}}" href="/schedule">Schedule</a>
  <span class="nav">Notes</span>
  <span class="nav">Billing</span>
  <span class="nav">Admin</span>
  {{if .SignedInName}}<span class="side-preview">Signed in as {{.SignedInName}}</span><form class="signout" method="post" action="/signout"><button type="submit">Sign out</button></form>{{else}}<span class="side-preview">Preview - no sign-in</span>{{end}}
</aside>{{end}}`

const pageTemplate = `<!DOCTYPE html>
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
    <h1>Clients</h1>
    <div class="cards">
      <div class="card"><b>{{.ActiveCount}}</b>active</div>
      <div class="card"><b>{{.DischargedCount}}</b>discharged</div>
      <div class="card"><b>{{.ArchivedCount}}</b>archived</div>
    </div>
    <table>
      <thead>
        <tr><th>Name</th><th>Status</th><th>Phone</th><th>Email</th></tr>
      </thead>
      <tbody>
      {{range .Records}}
        <tr>
          <td class="name"><a href="/clients/{{.ID}}">{{.LegalName}}</a></td>
          <td><span class="pill {{.Status}}">{{.Status}}</span></td>
          <td class="phone">{{.Phone}}</td>
          <td>{{.Email}}</td>
        </tr>
      {{end}}
      </tbody>
    </table>
  </main>
</div>
</body>
</html>
`

type pageData struct {
	HeaderLine      string
	SchedulePage    bool
	SignedInName    string
	Records         []clientfixtures.Record
	ActiveCount     int
	DischargedCount int
	ArchivedCount   int
}

type pageHandler struct {
	recs       []clientfixtures.Record
	tmpl       *template.Template
	schedule   *scheduleHandler
	patient    *patientHandler
	active     int
	discharged int
	archived   int
}

func statusCounts(recs []clientfixtures.Record) (active, discharged, archived int) {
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
	return
}

func newHandler(recs []clientfixtures.Record) http.Handler {
	active, discharged, archived := statusCounts(recs)
	return &pageHandler{
		recs:       recs,
		tmpl:       template.Must(template.New("page").Parse(sidebarTemplate + pageTemplate)),
		schedule:   newScheduleHandler(recs),
		patient:    newPatientHandler(recs),
		active:     active,
		discharged: discharged,
		archived:   archived,
	}
}

func (h *pageHandler) render(w http.ResponseWriter, r *http.Request, signedInName string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var buf bytes.Buffer
	if err := h.tmpl.Execute(&buf, pageData{
		HeaderLine:      clientfixtures.HeaderLine,
		SchedulePage:    false,
		SignedInName:    signedInName,
		Records:         h.recs,
		ActiveCount:     h.active,
		DischargedCount: h.discharged,
		ArchivedCount:   h.archived,
	}); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(buf.Bytes())
	}
}

func (h *pageHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", securityPolicy)
	w.Header().Set("X-Content-Type-Options", "nosniff")

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusMethodNotAllowed)
		_, _ = w.Write([]byte("method not allowed\n"))
		return
	}

	switch r.URL.Path {
	case "/":
		h.render(w, r, "")
	case "/schedule":
		h.schedule.ServeHTTP(w, r)
	case "/ui/workshop.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(workshopCSS)
		}
	case "/brand/lockup.svg":
		w.Header().Set("Content-Type", "image/svg+xml")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(assets.LockupColorSVG)
		}
	case "/brand/lockup-reverse.svg":
		w.Header().Set("Content-Type", "image/svg+xml")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(assets.LockupReverseSVG)
		}
	default:
		if strings.HasPrefix(r.URL.Path, "/clients/") {
			h.patient.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("not found\n"))
	}
}
