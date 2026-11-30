//go:build !assembly || m_stafftime

package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"newmill-platform/client/coreclient"
)

// The Time pages: clock in and out, a staff member's own timesheet, and for
// admins the period's timesheets, corrections, approval and the payroll
// file. They ask the server's staff time routes, which answer 404 when the
// server does not carry the module; the pages then say time is off. The
// server counts the hours and decides who may do what; the pages only show
// what it answers. The payroll file is handed to the window as a download
// and kept nowhere by the window.

// stafftimeAPI is what the Time pages ask of the server.
// *coreclient.Client implements it; tests use a fake.
type stafftimeAPI interface {
	ClockIn(ctx context.Context, note string) (coreclient.Punch, error)
	ClockOut(ctx context.Context, note string) (coreclient.Punch, error)
	CurrentPunch(ctx context.Context) (*coreclient.Punch, error)
	PayPeriods(ctx context.Context, around string) ([]coreclient.PayPeriod, error)
	Timesheet(ctx context.Context, userID, periodStart string) (coreclient.Timesheet, error)
	SubmitTimesheet(ctx context.Context, userID, periodStart string) (coreclient.Timesheet, error)
	ApproveTimesheet(ctx context.Context, userID, periodStart string) (coreclient.Timesheet, error)
	ReopenTimesheet(ctx context.Context, userID, periodStart, reason string) (coreclient.Timesheet, error)
	TimeSummary(ctx context.Context, periodStart string) ([]coreclient.TimeSummaryRow, error)
	AddPunch(ctx context.Context, userID string, in, out time.Time, reason string) (coreclient.Punch, error)
	EditPunch(ctx context.Context, punchID string, in, out time.Time, reason string) (coreclient.Punch, error)
	SetPayrollRef(ctx context.Context, userID, ref string) error
	ExportPayroll(ctx context.Context, periodStart string) (coreclient.PayrollFile, error)
}

var _ stafftimeAPI = (*coreclient.Client)(nil)

const timeOff = "Staff time is off on this server."

// Notices chosen by a code in the address, never by text from it.
var timeNotices = map[string]string{
	"in":        "Clocked in.",
	"out":       "Clocked out.",
	"submitted": "Submitted. An admin approves it before payroll.",
	"approved":  "Approved.",
	"reopened":  "Open again for changes.",
	"added":     "Punch added.",
	"edited":    "Punch changed. The old times are kept in its history.",
	"ref":       "Payroll reference saved.",
}

// Limits the pages check before asking the server, which checks them again.
const timeMaxText = 280

var (
	timeDateRE = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	timeRefRE  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// timeFlagText says each server flag in words.
var timeFlagText = map[string]string{
	"open_punch": "A punch is still open",
	"long_punch": "A punch is over 16 hours",
	"edited":     "Changed by an admin",
}

func (h *liveHandler) timeAPI() (stafftimeAPI, bool) {
	t, ok := h.api.(stafftimeAPI)
	return t, ok
}

// timeRoutes serves everything under /time.
func (h *liveHandler) timeRoutes(w http.ResponseWriter, r *http.Request) {
	t, ok := h.timeAPI()
	if !ok {
		_, me := h.state()
		h.render(w, r, "message", pageView{Title: "Time", Me: me, Nav: "time", Error: timeOff})
		return
	}
	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err != nil {
			writePlain(w, http.StatusBadRequest, "bad request\n")
			return
		}
	}
	path := r.URL.Path
	post := r.Method == http.MethodPost
	q := r.URL.Query()
	period := timeDate(q.Get("period"))
	if post {
		period = timeDate(r.FormValue("period"))
	}
	switch {
	case path == "/time" && !post:
		h.timePage(w, r, t, period, timeNotices[q.Get("notice")], "")
	case path == "/time/clock-in" && post:
		h.timeClock(w, r, t, true)
	case path == "/time/clock-out" && post:
		h.timeClock(w, r, t, false)
	case path == "/time/submit" && post:
		h.timeSubmit(w, r, t, period)
	case path == "/time/team" && !post:
		h.timeTeamPage(w, r, t, period, timeNotices[q.Get("notice")], "")
	case path == "/time/export" && post:
		h.timeExport(w, r, t, period)
	case strings.HasPrefix(path, "/time/team/"):
		user, rest, _ := strings.Cut(strings.TrimPrefix(path, "/time/team/"), "/")
		if user == "" {
			writePlain(w, http.StatusNotFound, "not found\n")
			return
		}
		switch {
		case rest == "" && !post:
			h.timePersonPage(w, r, t, user, period, timeNotices[q.Get("notice")], "")
		case rest == "approve" && post:
			h.timeApprove(w, r, t, user, period)
		case rest == "reopen" && post:
			h.timeReopen(w, r, t, user, period)
		case rest == "punches" && post:
			h.timePunch(w, r, t, user, "", period)
		case strings.HasPrefix(rest, "punches/") && post && len(rest) > len("punches/"):
			h.timePunch(w, r, t, user, strings.TrimPrefix(rest, "punches/"), period)
		case rest == "ref" && post:
			h.timeRef(w, r, t, user, period)
		default:
			writePlain(w, http.StatusNotFound, "not found\n")
		}
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

// timeDate keeps v when it looks like a date, else "" (the current period).
func timeDate(v string) string {
	if timeDateRE.MatchString(v) {
		return v
	}
	return ""
}

// timeOffErr reports whether err means the server does not carry staff time.
func timeOffErr(err error) bool {
	var api *coreclient.APIError
	return errors.As(err, &api) && api.Status == http.StatusNotFound
}

// timeFriendly says the module's own refusals in words.
func timeFriendly(err error) string {
	var api *coreclient.APIError
	if errors.As(err, &api) && api.Status == http.StatusConflict {
		switch api.Code {
		case "locked":
			return "That timesheet is submitted or approved. Reopen it to change it."
		case "conflict":
			return "That clashes with time already saved, such as a punch still open or one that overlaps."
		case "not_ready":
			return "Some timesheets in this period are not approved yet."
		}
	}
	return friendly(err)
}

// hm says minutes as hours and minutes, "7:05".
func hm(min int) string {
	if min < 0 {
		min = 0
	}
	return fmt.Sprintf("%d:%02d", min/60, min%60)
}

type periodOpt struct {
	Start, Label string
	Selected     bool
}

type punchRow struct {
	ID, In, Out       string
	InValue, OutValue string // for datetime-local fields, in the window's zone
	Open, Edited      bool
	Admin             bool // added by an admin
	Note              string
}

type dayRow struct {
	Label, Worked, Scheduled string
	Punches                  []punchRow
}

type weekRow struct{ Label, Regular, Overtime string }

type sheetView struct {
	Status, PeriodLabel       string
	Regular, Overtime, Total  string
	Days                      []dayRow
	Weeks                     []weekRow
	Flags                     []string
	SubmittedAt, ApprovedAt   *time.Time
	HasScheduled, HasAnything bool
}

func dateLabel(d, layout string) string {
	t, err := time.Parse("2006-01-02", d)
	if err != nil {
		return d
	}
	return t.Format(layout)
}

func (h *liveHandler) localInput(t time.Time) string { return t.In(h.loc).Format("2006-01-02T15:04") }

func (h *liveHandler) sheetRows(ts coreclient.Timesheet) sheetView {
	v := sheetView{Status: ts.Status, Regular: hm(ts.Regular), Overtime: hm(ts.Overtime), Total: hm(ts.Regular + ts.Overtime),
		PeriodLabel: dateLabel(ts.PeriodStart, "2 Jan") + " to " + dateLabel(ts.PeriodEnd, "2 Jan 2006"),
		SubmittedAt: ts.SubmittedAt, ApprovedAt: ts.ApprovedAt}
	for _, f := range ts.Flags {
		if s, ok := timeFlagText[f]; ok {
			v.Flags = append(v.Flags, s)
		}
	}
	for _, d := range ts.Days {
		row := dayRow{Label: dateLabel(d.Date, "Mon 2 Jan"), Worked: hm(d.Worked)}
		if d.Scheduled != nil {
			row.Scheduled = hm(*d.Scheduled)
			v.HasScheduled = true
		}
		for _, p := range d.Punches {
			pr := punchRow{ID: p.ID, In: p.In.In(h.loc).Format("15:04"), InValue: h.localInput(p.In), Open: p.Out == nil,
				Edited: p.Edited, Admin: p.Source == "admin", Note: p.Note}
			if p.Out != nil {
				pr.Out, pr.OutValue = p.Out.In(h.loc).Format("15:04"), h.localInput(*p.Out)
			}
			row.Punches = append(row.Punches, pr)
			v.HasAnything = true
		}
		v.Days = append(v.Days, row)
	}
	for _, wk := range ts.Weeks {
		v.Weeks = append(v.Weeks, weekRow{Label: dateLabel(wk.Start, "2 Jan"), Regular: hm(wk.Regular), Overtime: hm(wk.Overtime)})
	}
	return v
}

// periodOpts asks the periods around period ("" for today) and marks the
// one shown: period, or the one holding today.
func (h *liveHandler) periodOpts(ctx context.Context, t stafftimeAPI, period string) ([]periodOpt, string, error) {
	ps, err := t.PayPeriods(ctx, period)
	if err != nil {
		return nil, "", err
	}
	pick := period
	if pick == "" {
		today := h.clock().In(h.loc).Format("2006-01-02")
		for _, p := range ps {
			if p.Start <= today && today <= p.End {
				pick = p.Start
			}
		}
	}
	var out []periodOpt
	for _, p := range ps {
		out = append(out, periodOpt{Start: p.Start, Label: dateLabel(p.Start, "2 Jan") + " to " + dateLabel(p.End, "2 Jan 2006"), Selected: p.Start == pick})
	}
	return out, pick, nil
}

// sheetArgs is what the "sheet" template shows; Editable adds the admin's
// change form under each closed punch.
type sheetArgs struct {
	Sheet          sheetView
	Editable       bool
	UserID, Period string
}

// periodArgs is what the "periods" picker shows; Action is the page it
// reloads.
type periodArgs struct {
	Action  string
	Periods []periodOpt
}

type timeView struct {
	Off     bool
	Open    *punchRow
	Periods periodArgs
	Period  string
	Status  string
	Sheet   sheetArgs
	Admin   bool
}

func (h *liveHandler) timePage(w http.ResponseWriter, r *http.Request, t stafftimeAPI, period, notice, errMsg string) {
	ctx := r.Context()
	_, me := h.state()
	v := timeView{Admin: me.Role == "admin"}
	page := pageView{Title: "Time", Me: me, Nav: "time", Notice: notice, Error: errMsg, Data: &v}
	open, err := t.CurrentPunch(ctx)
	if err != nil {
		if timeOffErr(err) {
			v.Off = true
			h.render(w, r, "time", page)
			return
		}
		h.fail(w, r, err)
		return
	}
	if open != nil {
		v.Open = &punchRow{ID: open.ID, In: open.In.In(h.loc).Format("Mon 2 Jan 15:04"), Note: open.Note}
	}
	opts, pick, err := h.periodOpts(ctx, t, period)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	v.Periods, v.Period = periodArgs{Action: "/time", Periods: opts}, pick
	ts, err := t.Timesheet(ctx, "", pick)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		page.Error = timeFriendly(err)
		h.render(w, r, "time", page)
		return
	}
	v.Sheet, v.Status = sheetArgs{Sheet: h.sheetRows(ts), Period: pick}, ts.Status
	h.render(w, r, "time", page)
}

func (h *liveHandler) timeClock(w http.ResponseWriter, r *http.Request, t stafftimeAPI, in bool) {
	note := strings.TrimSpace(r.FormValue("note"))
	if len([]rune(note)) > timeMaxText {
		h.timePage(w, r, t, "", "", "A note is up to 280 characters.")
		return
	}
	var err error
	if in {
		_, err = t.ClockIn(r.Context(), note)
	} else {
		_, err = t.ClockOut(r.Context(), note)
	}
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.timePage(w, r, t, "", "", timeFriendly(err))
		return
	}
	if in {
		redirect(w, "/time?notice=in")
		return
	}
	redirect(w, "/time?notice=out")
}

func timeBack(base, period, notice string) string {
	q := url.Values{}
	if period != "" {
		q.Set("period", period)
	}
	if notice != "" {
		q.Set("notice", notice)
	}
	if len(q) == 0 {
		return base
	}
	return base + "?" + q.Encode()
}

func (h *liveHandler) timeSubmit(w http.ResponseWriter, r *http.Request, t stafftimeAPI, period string) {
	if _, err := t.SubmitTimesheet(r.Context(), "", period); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.timePage(w, r, t, period, "", timeFriendly(err))
		return
	}
	redirect(w, timeBack("/time", period, "submitted"))
}

type teamRow struct {
	coreclient.TimeSummaryRow
	Regular, Overtime string
	FlagText          []string
}

type teamView struct {
	Off      bool
	Periods  periodArgs
	Period   string
	Rows     []teamRow
	NotReady []string
	Ready    bool
}

func (h *liveHandler) timeTeamPage(w http.ResponseWriter, r *http.Request, t stafftimeAPI, period, notice, errMsg string) {
	h.timeTeamView(w, r, t, period, notice, errMsg, nil)
}

func (h *liveHandler) timeTeamView(w http.ResponseWriter, r *http.Request, t stafftimeAPI, period, notice, errMsg string, notReady []string) {
	ctx := r.Context()
	_, me := h.state()
	v := teamView{}
	page := pageView{Title: "Time", Me: me, Nav: "time", Notice: notice, Error: errMsg, Data: &v}
	opts, pick, err := h.periodOpts(ctx, t, period)
	if err != nil {
		if timeOffErr(err) {
			v.Off = true
			h.render(w, r, "timeteam", page)
			return
		}
		h.fail(w, r, err)
		return
	}
	v.Periods, v.Period = periodArgs{Action: "/time/team", Periods: opts}, pick
	rows, err := t.TimeSummary(ctx, pick)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		page.Error = timeFriendly(err)
		h.render(w, r, "timeteam", page)
		return
	}
	names := map[string]string{}
	v.Ready = true
	for _, x := range rows {
		row := teamRow{TimeSummaryRow: x, Regular: hm(x.Regular), Overtime: hm(x.Overtime)}
		for _, f := range x.Flags {
			if s, ok := timeFlagText[f]; ok {
				row.FlagText = append(row.FlagText, s)
			}
		}
		if x.HasTime && x.Status != "approved" {
			v.Ready = false
		}
		names[x.UserID] = x.Name
		v.Rows = append(v.Rows, row)
	}
	for _, id := range notReady {
		v.NotReady = append(v.NotReady, msgName(names, id, "Someone not listed"))
	}
	h.render(w, r, "timeteam", page)
}

// timeExport hands the window the period's payroll file as a download.
func (h *liveHandler) timeExport(w http.ResponseWriter, r *http.Request, t stafftimeAPI, period string) {
	if period == "" {
		h.timeTeamPage(w, r, t, "", "", "Pick a pay period.")
		return
	}
	f, err := t.ExportPayroll(r.Context(), period)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		var nr *coreclient.NotReadyError
		if errors.As(err, &nr) {
			h.timeTeamView(w, r, t, period, "", timeFriendly(err), nr.UserIDs)
			return
		}
		h.timeTeamPage(w, r, t, period, "", timeFriendly(err))
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", "text/csv; charset=utf-8")
	hd.Set("Content-Disposition", `attachment; filename="`+f.Filename+`"`)
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(f.Data)
}

type personView struct {
	UserID, Name string
	Periods      periodArgs
	Period       string
	Status       string
	Sheet        sheetArgs
	Ref          string
	Editable     bool
}

func (h *liveHandler) timePersonPage(w http.ResponseWriter, r *http.Request, t stafftimeAPI, user, period, notice, errMsg string) {
	ctx := r.Context()
	_, me := h.state()
	v := personView{UserID: user, Name: "Staff member"}
	opts, pick, err := h.periodOpts(ctx, t, period)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	v.Periods, v.Period = periodArgs{Action: "/time/team/" + url.PathEscape(user), Periods: opts}, pick
	ts, err := t.Timesheet(ctx, user, pick)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.render(w, r, "message", pageView{Title: "Time", Me: me, Nav: "time", Error: timeFriendly(err)})
		return
	}
	if rows, err := t.TimeSummary(ctx, pick); err == nil {
		for _, x := range rows {
			if x.UserID == user {
				v.Name, v.Ref = x.Name, x.PayrollRef
			}
		}
	}
	v.Status, v.Editable = ts.Status, ts.Status == "open"
	v.Sheet = sheetArgs{Sheet: h.sheetRows(ts), Editable: v.Editable, UserID: user, Period: pick}
	h.render(w, r, "timeperson", pageView{Title: "Time", Me: me, Nav: "time", Notice: notice, Error: errMsg, Data: &v})
}

func (h *liveHandler) timePersonDone(w http.ResponseWriter, r *http.Request, t stafftimeAPI, user, period, notice string, err error) {
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.timePersonPage(w, r, t, user, period, "", timeFriendly(err))
		return
	}
	redirect(w, timeBack("/time/team/"+url.PathEscape(user), period, notice))
}

func (h *liveHandler) timeApprove(w http.ResponseWriter, r *http.Request, t stafftimeAPI, user, period string) {
	_, err := t.ApproveTimesheet(r.Context(), user, period)
	h.timePersonDone(w, r, t, user, period, "approved", err)
}

func (h *liveHandler) timeReopen(w http.ResponseWriter, r *http.Request, t stafftimeAPI, user, period string) {
	reason, ok := checkText(r.FormValue("reason"), timeMaxText)
	if !ok {
		h.timePersonPage(w, r, t, user, period, "", "Say why it is reopened, in up to 280 characters.")
		return
	}
	_, err := t.ReopenTimesheet(r.Context(), user, period, reason)
	h.timePersonDone(w, r, t, user, period, "reopened", err)
}

// timePunch adds a punch (punchID "") or changes one.
func (h *liveHandler) timePunch(w http.ResponseWriter, r *http.Request, t stafftimeAPI, user, punchID, period string) {
	in, errIn := time.ParseInLocation("2006-01-02T15:04", r.FormValue("clock_in"), h.loc)
	out, errOut := time.ParseInLocation("2006-01-02T15:04", r.FormValue("clock_out"), h.loc)
	reason, ok := checkText(r.FormValue("reason"), timeMaxText)
	if errIn != nil || errOut != nil || !out.After(in) || !ok {
		h.timePersonPage(w, r, t, user, period, "", "Give a clock-in, a later clock-out, and why, in up to 280 characters.")
		return
	}
	var err error
	notice := "added"
	if punchID == "" {
		_, err = t.AddPunch(r.Context(), user, in, out, reason)
	} else {
		notice = "edited"
		_, err = t.EditPunch(r.Context(), punchID, in, out, reason)
	}
	h.timePersonDone(w, r, t, user, period, notice, err)
}

func (h *liveHandler) timeRef(w http.ResponseWriter, r *http.Request, t stafftimeAPI, user, period string) {
	ref := strings.TrimSpace(r.FormValue("payroll_ref"))
	if !timeRefRE.MatchString(ref) {
		h.timePersonPage(w, r, t, user, period, "", "A payroll reference is 1 to 64 letters, digits, - or _.")
		return
	}
	h.timePersonDone(w, r, t, user, period, "ref", t.SetPayrollRef(r.Context(), user, ref))
}

// timeSheetTmpl is the timesheet table both the staff and the admin pages
// show; edit adds the admin's change form under each punch.
const timeSheetTmpl = `{{define "sheet"}}{{$s := .Sheet}}
<p class="hint">{{$s.PeriodLabel}}. <span class="pill {{if eq $s.Status "approved"}}confirmed{{else if eq $s.Status "submitted"}}active{{else}}archived{{end}}">{{$s.Status}}</span>
{{if $s.SubmittedAt}} Submitted {{stampp $s.SubmittedAt}}.{{end}}{{if $s.ApprovedAt}} Approved {{stampp $s.ApprovedAt}}.{{end}}</p>
{{if $s.Flags}}<ul class="hint">{{range $s.Flags}}<li>{{.}}</li>{{end}}</ul>{{end}}
<table><thead><tr><th>Day</th><th>Punches</th><th>Worked</th>{{if $s.HasScheduled}}<th>Scheduled</th>{{end}}</tr></thead><tbody>
{{range $s.Days}}<tr><td class="name">{{.Label}}</td>
  <td>{{range .Punches}}<div>{{.In}} to {{if .Open}}<i>still in</i>{{else}}{{.Out}}{{end}}{{if .Edited}} <span class="pill archived">edited</span>{{end}}{{if .Admin}} <span class="pill archived">added</span>{{end}}{{if .Note}} <span class="hint">{{.Note}}</span>{{end}}
  {{if and $.Editable (not .Open)}}<details><summary>Change</summary><form class="record" method="post" action="/time/team/{{$.UserID}}/punches/{{.ID}}">
    <input type="hidden" name="period" value="{{$.Period}}">
    <label>In <input type="datetime-local" name="clock_in" value="{{.InValue}}" required></label>
    <label>Out <input type="datetime-local" name="clock_out" value="{{.OutValue}}" required></label>
    <label class="span2">Why <input name="reason" maxlength="280" required></label>
    <p><button type="submit">Save change</button></p></form></details>{{end}}</div>{{end}}</td>
  <td>{{.Worked}}</td>{{if $s.HasScheduled}}<td>{{.Scheduled}}</td>{{end}}</tr>
{{end}}</tbody></table>
<table><thead><tr><th>Week of</th><th>Regular</th><th>Overtime</th></tr></thead><tbody>
{{range $s.Weeks}}<tr><td>{{.Label}}</td><td>{{.Regular}}</td><td>{{.Overtime}}</td></tr>{{end}}
<tr><td><b>Period</b></td><td><b>{{$s.Regular}}</b></td><td><b>{{$s.Overtime}}</b></td></tr></tbody></table>
<p class="hint">Hours are shown as hours:minutes. Total {{$s.Total}}.</p>{{end}}`

// timePeriodTmpl is the period picker; action is the page it reloads.
const timePeriodTmpl = `{{define "periods"}}<form class="inline" method="get" action="{{.Action}}">
  <select name="period">{{range .Periods}}<option value="{{.Start}}"{{if .Selected}} selected{{end}}>{{.Label}}</option>{{end}}</select>
  <button type="submit" class="quiet">Show</button>
</form>{{end}}`

func init() {
	livePages["time"] = `{{define "content"}}{{$d := .Data}}<h1>Time</h1>
{{if $d.Off}}<p class="empty">Staff time is off on this server. When it runs, clocking in and timesheets show here.</p>{{else}}
{{if $d.Admin}}<p><a href="/time/team{{if $d.Period}}?period={{$d.Period}}{{end}}">Team timesheets and payroll</a></p>{{end}}
<section class="panel">
{{if $d.Open}}<p>Clocked in since <b>{{$d.Open.In}}</b>.{{if $d.Open.Note}} <span class="hint">{{$d.Open.Note}}</span>{{end}}</p>
  <form class="inline" method="post" action="/time/clock-out"><input name="note" maxlength="280" placeholder="Note (optional)"> <button type="submit">Clock out</button></form>
{{else}}<p>You are clocked out.</p>
  <form class="inline" method="post" action="/time/clock-in"><input name="note" maxlength="280" placeholder="Note (optional)"> <button type="submit">Clock in</button></form>{{end}}
</section>
{{if $d.Periods.Periods}}<section class="panel"><h2>Your timesheet</h2>
{{template "periods" $d.Periods}}
{{if $d.Status}}{{template "sheet" $d.Sheet}}{{end}}
{{if eq $d.Status "open"}}<form class="inline" method="post" action="/time/submit"><input type="hidden" name="period" value="{{$d.Period}}"><button type="submit">Submit for approval</button></form>{{end}}
</section>{{end}}
{{end}}{{end}}` + timeSheetTmpl + timePeriodTmpl
	livePages["timeteam"] = `{{define "content"}}{{$d := .Data}}<div class="crumbs"><a href="/time">Time</a></div><h1>Team timesheets</h1>
{{if $d.Off}}<p class="empty">Staff time is off on this server.</p>{{else}}
{{template "periods" $d.Periods}}
{{if $d.NotReady}}<p class="hint">Not approved yet:</p><ul>{{range $d.NotReady}}<li>{{.}}</li>{{end}}</ul>{{end}}
{{if $d.Rows}}<table><thead><tr><th>Name</th><th>Payroll ref</th><th>State</th><th>Regular</th><th>Overtime</th><th>Check</th></tr></thead><tbody>
{{range $d.Rows}}<tr><td class="name"><a href="/time/team/{{.UserID}}?period={{$d.Period}}">{{.Name}}</a></td>
  <td>{{if .PayrollRef}}{{.PayrollRef}}{{else}}<span class="hint">none</span>{{end}}</td>
  <td>{{if .HasTime}}<span class="pill {{if eq .Status "approved"}}confirmed{{else if eq .Status "submitted"}}active{{else}}archived{{end}}">{{.Status}}</span>{{else}}<span class="hint">no time</span>{{end}}</td>
  <td>{{.Regular}}</td><td>{{.Overtime}}</td><td>{{range .FlagText}}<div class="hint">{{.}}</div>{{end}}</td></tr>
{{end}}</tbody></table>{{else}}<p class="empty">No staff in this period.</p>{{end}}
<section class="panel"><h2>Payroll file</h2>
<p class="hint">A CSV file with each person's regular and overtime hours by week, for your payroll service. It can be made once every timesheet with time in the period is approved. Each one made is recorded.</p>
<form class="inline" method="post" action="/time/export"><input type="hidden" name="period" value="{{$d.Period}}"><button type="submit"{{if not $d.Ready}} disabled{{end}}>Download payroll file</button></form>
</section>{{end}}{{end}}` + timePeriodTmpl
	livePages["timeperson"] = `{{define "content"}}{{$d := .Data}}<div class="crumbs"><a href="/time/team?period={{$d.Period}}">Team timesheets</a></div><h1>{{$d.Name}}</h1>
{{template "periods" $d.Periods}}
{{template "sheet" $d.Sheet}}
<section class="panel">
{{if eq $d.Status "submitted"}}<form class="inline" method="post" action="/time/team/{{$d.UserID}}/approve"><input type="hidden" name="period" value="{{$d.Period}}"><button type="submit">Approve</button></form>{{end}}
{{if ne $d.Status "open"}}<form class="record" method="post" action="/time/team/{{$d.UserID}}/reopen"><input type="hidden" name="period" value="{{$d.Period}}">
  <label class="span2">Why reopen <input name="reason" maxlength="280" required></label><p><button type="submit" class="quiet">Reopen for changes</button></p></form>{{end}}
</section>
{{if $d.Editable}}<section class="panel"><h2>Add a punch</h2>
<form class="record" method="post" action="/time/team/{{$d.UserID}}/punches"><input type="hidden" name="period" value="{{$d.Period}}">
  <label>In <input type="datetime-local" name="clock_in" required></label>
  <label>Out <input type="datetime-local" name="clock_out" required></label>
  <label class="span2">Why <input name="reason" maxlength="280" required></label>
  <p><button type="submit">Add punch</button></p></form></section>{{end}}
<section class="panel"><h2>Payroll reference</h2>
<p class="hint">The id your payroll service knows this person by. It goes in the payroll file instead of anything personal.</p>
<form class="inline" method="post" action="/time/team/{{$d.UserID}}/ref"><input type="hidden" name="period" value="{{$d.Period}}">
  <input name="payroll_ref" maxlength="64" pattern="[A-Za-z0-9_-]{1,64}" required value="{{$d.Ref}}"> <button type="submit">Save</button></form>
</section>{{end}}` + timeSheetTmpl + timePeriodTmpl
}
