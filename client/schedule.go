package main

import (
	"bytes"
	"html/template"
	"net/http"
	"strings"
	"time"

	"newmill-platform/internal/modules/clientrecord/clientfixtures"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/schedfixtures"
)

var previewDay = time.Date(2026, time.November, 9, 0, 0, 0, 0, time.UTC)

const previewClinicianID = "4f2c8d1a-3b5e-4c7a-9d2e-1f3a5b7c9d0e"

const scheduleTemplate = `<!DOCTYPE html>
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
    <h1>Schedule</h1>
    <p>Monday 9 November 2026, times in UTC, SYNTH clinician</p>
    <div class="cards">
      <div class="card"><b>{{.BookedConfirmed}}</b>booked or confirmed</div>
      <div class="card"><b>{{.Attended}}</b>attended</div>
      <div class="card"><b>{{.CancelledNoShow}}</b>cancelled or no-show</div>
    </div>
    <table>
      <thead>
        <tr><th>Time</th><th>Client</th><th>Status</th></tr>
      </thead>
      <tbody>
      {{range .Rows}}
        <tr>
          <td>{{.Time}}</td>
          <td class="name">{{.Client}}</td>
          <td><span class="pill {{.Status}}">{{.StatusText}}</span></td>
        </tr>
      {{end}}
      </tbody>
    </table>
  </main>
</div>
</body>
</html>
`

type scheduleRow struct {
	Time       string
	Client     string
	Status     string
	StatusText string
}

type scheduleData struct {
	HeaderLine      string
	SchedulePage    bool
	BookedConfirmed int
	Attended        int
	CancelledNoShow int
	Rows            []scheduleRow
}

type scheduleHandler struct {
	tmpl *template.Template
	data scheduleData
}

func newScheduleHandler(recs []clientfixtures.Record) *scheduleHandler {
	ids := make([]string, 0, len(recs))
	byID := make(map[string]clientfixtures.Record, len(recs))
	for _, r := range recs {
		byID[r.ID] = r
		if r.Status == "active" {
			ids = append(ids, r.ID)
		}
	}

	appointments := schedfixtures.Day(1, "SYNTH-tenant-preview", previewClinicianID, previewDay, ids)
	rows := make([]scheduleRow, 0, len(appointments))
	bookedConfirmed, attended, cancelledNoShow := 0, 0, 0
	for _, a := range appointments {
		status := string(a.Status)
		switch a.Status {
		case scheduling.Booked, scheduling.Confirmed:
			bookedConfirmed++
		case scheduling.Attended:
			attended++
		case scheduling.Cancelled, scheduling.LateCancelled, scheduling.NoShow:
			cancelledNoShow++
		}
		rows = append(rows, scheduleRow{
			Time:       a.Start.Format("15:04") + "-" + a.End.Format("15:04"),
			Client:     byID[a.ClientRef].LegalName,
			Status:     status,
			StatusText: strings.ReplaceAll(status, "_", " "),
		})
	}

	return &scheduleHandler{
		tmpl: template.Must(template.New("schedule").Parse(sidebarTemplate + scheduleTemplate)),
		data: scheduleData{
			HeaderLine:      schedfixtures.HeaderLine,
			SchedulePage:    true,
			BookedConfirmed: bookedConfirmed,
			Attended:        attended,
			CancelledNoShow: cancelledNoShow,
			Rows:            rows,
		},
	}
}

func (h *scheduleHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", securityPolicy)
	w.Header().Set("X-Content-Type-Options", "nosniff")

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusMethodNotAllowed)
		_, _ = w.Write([]byte("method not allowed\n"))
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var buf bytes.Buffer
	if err := h.tmpl.Execute(&buf, h.data); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(buf.Bytes())
	}
}
