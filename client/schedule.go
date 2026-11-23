package main

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"strings"
	"time"

	"newmill-platform/internal/modules/clientrecord/clientfixtures"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/availability"
	"newmill-platform/internal/modules/scheduling/schedfixtures"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/modules/scheduling/slots"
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
    <h2>Open slots</h2>
    {{if .OpenSlotsUnavailable}}
    <p class="empty">Open slots are not available.</p>
    {{else if .OpenSlots}}
    <ul>
      {{range .OpenSlots}}
      <li>{{.}}</li>
      {{end}}
    </ul>
    {{else}}
    <p class="empty">No open slots.</p>
    {{end}}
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
	HeaderLine           string
	SchedulePage         bool
	SignedInName         string
	BookedConfirmed      int
	Attended             int
	CancelledNoShow      int
	Rows                 []scheduleRow
	OpenSlots            []string
	OpenSlotsUnavailable bool
}

type previewHours struct{}

func (previewHours) Rules(_ context.Context, _, _ string) ([]availability.WeeklyRule, error) {
	return []availability.WeeklyRule{{
		Weekday: time.Monday,
		Start:   "09:00",
		End:     "17:00",
	}}, nil
}

func (previewHours) Exceptions(_ context.Context, _, _ string, _, _ time.Time) ([]availability.Exception, error) {
	return nil, nil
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
			Client:     byID[a.CustomerRef].LegalName,
			Status:     status,
			StatusText: strings.ReplaceAll(status, "_", " "),
		})
	}

	openSlots := []string{}
	openSlotsUnavailable := false
	booked := schedsvc.NewMemoryStore()
	for _, a := range appointments {
		if err := booked.Put(a); err != nil {
			openSlotsUnavailable = true
			break
		}
	}
	if !openSlotsUnavailable {
		finder, err := slots.New(previewHours{}, booked)
		if err != nil {
			openSlotsUnavailable = true
		} else {
			free, err := finder.Free(context.Background(), "SYNTH-tenant-preview", previewClinicianID,
				time.UTC, previewDay, previewDay.Add(24*time.Hour), 50*time.Minute, 60*time.Minute)
			if err != nil {
				openSlotsUnavailable = true
			} else {
				for _, s := range free {
					openSlots = append(openSlots, s.Start.Format("15:04")+"-"+s.End.Format("15:04"))
				}
			}
		}
	}

	return &scheduleHandler{
		tmpl: template.Must(template.New("schedule").Parse(sidebarTemplate + scheduleTemplate)),
		data: scheduleData{
			HeaderLine:           schedfixtures.HeaderLine,
			SchedulePage:         true,
			BookedConfirmed:      bookedConfirmed,
			Attended:             attended,
			CancelledNoShow:      cancelledNoShow,
			Rows:                 rows,
			OpenSlots:            openSlots,
			OpenSlotsUnavailable: openSlotsUnavailable,
		},
	}
}

func (h *scheduleHandler) render(w http.ResponseWriter, r *http.Request, signedInName string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := h.data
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

func (h *scheduleHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
