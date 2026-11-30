//go:build !assembly || m_mileage

package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"newmill-platform/client/coreclient"
)

// The Mileage pages: a staff member's own trips in a pay period, and for
// admins each person's totals, marking a person's period paid, and the
// mileage file. They ask the server's mileage routes, which answer 404 when
// the server does not carry the module; the pages then say mileage is off.
// The server works out the commute, the claim and the amount; the pages
// only show what it answers. Trips can name a home: the pages show them and
// keep them nowhere.

// mileageAPI is what the Mileage pages ask of the server.
// *coreclient.Client implements it; tests use a fake.
type mileageAPI interface {
	MileagePurposes(ctx context.Context) ([]string, error)
	MyMileage(ctx context.Context, periodStart string) (coreclient.MileageView, error)
	AddTrip(ctx context.Context, in coreclient.TripInput) error
	VoidTrip(ctx context.Context, id string, version int) error
	MileageSummary(ctx context.Context, periodStart string) (coreclient.MileagePeriod, []coreclient.MileagePerson, error)
	MarkMileagePaid(ctx context.Context, userID, periodStart string) (int, error)
	ExportMileage(ctx context.Context, periodStart string) ([]byte, error)
}

var _ mileageAPI = (*coreclient.Client)(nil)

const mileageOff = "Mileage is off on this server."

// Notices chosen by a code in the address, never by text from it.
var mileageNotices = map[string]string{
	"added":  "Trip saved.",
	"voided": "Trip withdrawn.",
	"paid":   "Marked paid. Those trips keep the rate they were paid at.",
}

// Limits the pages check before asking the server, which checks them again.
const (
	mileageMaxPlace  = 200
	mileageMaxTenths = 20000
)

var (
	mileageDateRE = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	mileageDistRE = regexp.MustCompile(`^\d{1,4}(\.\d)?$`)
	mileageIDRE   = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)
)

func (h *liveHandler) mileageAPI() (mileageAPI, bool) {
	m, ok := h.api.(mileageAPI)
	return m, ok
}

func mileageDate(s string) string {
	if mileageDateRE.MatchString(s) {
		return s
	}
	return ""
}

// mileageRoutes serves everything under /mileage.
func (h *liveHandler) mileageRoutes(w http.ResponseWriter, r *http.Request) {
	m, ok := h.mileageAPI()
	if !ok {
		_, me := h.state()
		h.render(w, r, "message", pageView{Title: "Mileage", Me: me, Nav: "mileage", Error: mileageOff})
		return
	}
	post := r.Method == http.MethodPost
	if post {
		if err := r.ParseForm(); err != nil {
			writePlain(w, http.StatusBadRequest, "bad request\n")
			return
		}
	}
	q := r.URL.Query()
	period := mileageDate(q.Get("period"))
	if post {
		period = mileageDate(r.FormValue("period"))
	}
	path := r.URL.Path
	switch {
	case path == "/mileage" && !post:
		h.mileagePage(w, r, m, period, mileageNotices[q.Get("notice")], "", nil)
	case path == "/mileage/trips" && post:
		h.mileageAdd(w, r, m, period)
	case strings.HasPrefix(path, "/mileage/trips/") && strings.HasSuffix(path, "/void") && post:
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/mileage/trips/"), "/void")
		h.mileageVoid(w, r, m, id, period)
	case path == "/mileage/team" && !post:
		h.mileageTeamPage(w, r, m, period, mileageNotices[q.Get("notice")], "")
	case path == "/mileage/team/paid" && post:
		h.mileagePaid(w, r, m, period)
	case path == "/mileage/export" && post:
		h.mileageExport(w, r, m, period)
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

// mileageFriendly says a refusal in the module's words.
func mileageFriendly(err error) string {
	var api *coreclient.APIError
	if errors.As(err, &api) {
		switch api.Status {
		case http.StatusNotFound:
			return "Not found, or not yours to change."
		case http.StatusConflict:
			return "That trip changed or was paid since this page was read. Open the page again."
		}
	}
	return friendly(err)
}

func mileageIsOff(err error) bool {
	var api *coreclient.APIError
	return errors.As(err, &api) && api.Status == http.StatusNotFound
}

// tenthsText writes tenths of a unit as a decimal: 125 is "12.5".
func tenthsText(n int) string { return strconv.Itoa(n/10) + "." + strconv.Itoa(n%10) }

// moneyText writes thousandths of the currency with two places.
func moneyText(th int) string {
	c := th / 10
	frac := strconv.Itoa(c % 100)
	if len(frac) == 1 {
		frac = "0" + frac
	}
	return strconv.Itoa(c/100) + "." + frac
}

// parseTenths reads "12.5" as 125. It refuses more than one decimal place.
func parseTenths(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if !mileageDistRE.MatchString(s) {
		return 0, false
	}
	whole, frac, _ := strings.Cut(s, ".")
	w, err := strconv.Atoi(whole)
	if err != nil {
		return 0, false
	}
	n := w * 10
	if frac != "" {
		n += int(frac[0] - '0')
	}
	return n, n > 0 && n <= mileageMaxTenths
}

// periodNeighbours works out the periods before and after one, from its
// start and end. Two-week and weekly periods have a fixed length; a half
// month starts on the 1st and ends on the 15th, or starts on the 16th and
// ends on the month's last day.
func periodNeighbours(start, end string) (prev, next string) {
	s, err1 := time.Parse("2006-01-02", start)
	e, err2 := time.Parse("2006-01-02", end)
	if err1 != nil || err2 != nil || e.Before(s) {
		return "", ""
	}
	next = e.AddDate(0, 0, 1).Format("2006-01-02")
	lastOfMonth := e.AddDate(0, 0, 1).Day() == 1
	switch {
	case s.Day() == 1 && e.Day() == 15:
		prev = time.Date(s.Year(), s.Month()-1, 16, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
	case s.Day() == 16 && lastOfMonth && s.Month() == e.Month():
		prev = time.Date(s.Year(), s.Month(), 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
	default:
		days := int(e.Sub(s).Hours()/24) + 1
		prev = s.AddDate(0, 0, -days).Format("2006-01-02")
	}
	return prev, next
}

type mileageRow struct {
	ID, Date, From, To, Purpose      string
	Distance, Commute, Claim, Amount string
	Status                           string
	Version                          int
	Open                             bool
}

type mileageForm struct {
	Date, Distance, From, To, Purpose string
}

type mileageView struct {
	Off, Admin              bool
	Period, End, Prev, Next string
	Unit, Rate              string
	Purposes                []string
	Rows                    []mileageRow
	Driven, Claimed, Amount string
	Today                   string
	Form                    mileageForm
}

func (h *liveHandler) mileagePage(w http.ResponseWriter, r *http.Request, m mileageAPI, period, notice, errMsg string, form *mileageForm) {
	ctx := r.Context()
	_, me := h.state()
	v := mileageView{Admin: mileageOffice(me), Today: h.clock().In(h.loc).Format("2006-01-02")}
	view, err := m.MyMileage(ctx, period)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		if mileageIsOff(err) {
			v.Off = true
			h.render(w, r, "mileage", pageView{Title: "Mileage", Me: me, Nav: "mileage", Data: v})
			return
		}
		if period != "" {
			// A period the server does not know: show the current one.
			view, err = m.MyMileage(ctx, "")
		}
		if err != nil {
			h.fail(w, r, err)
			return
		}
		errMsg = "That is not the start of a pay period. Showing the current one."
	}
	v.Purposes, err = m.MileagePurposes(ctx)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	v.Period, v.End, v.Unit = view.Period.Start, view.Period.End, view.Unit
	v.Prev, v.Next = periodNeighbours(v.Period, v.End)
	v.Rate = moneyText(view.Rate) // per unit, shown to the cent unless it has a tenth of a cent
	if view.Rate%10 != 0 {
		v.Rate = strconv.Itoa(view.Rate/1000) + "." + leftPad(strconv.Itoa(view.Rate%1000), 3)
	}
	claims := map[string]coreclient.MileageClaim{}
	for _, c := range view.Claims {
		claims[c.TripID] = c
	}
	var driven, claimed, amount int
	for _, t := range view.Trips {
		c := claims[t.ID]
		v.Rows = append(v.Rows, mileageRow{ID: t.ID, Date: t.Date, From: t.From, To: t.To, Purpose: t.Purpose,
			Distance: tenthsText(t.Tenths), Commute: tenthsText(c.Commute), Claim: tenthsText(c.Claim), Amount: moneyText(c.Amount),
			Status: t.Status, Version: t.Version, Open: t.Status == "submitted"})
		if t.Status != "voided" {
			driven += t.Tenths
			claimed += c.Claim
			amount += c.Amount
		}
	}
	v.Driven, v.Claimed, v.Amount = tenthsText(driven), tenthsText(claimed), moneyText(amount)
	if form != nil {
		v.Form = *form
	} else {
		v.Form = mileageForm{Date: v.Today}
	}
	h.render(w, r, "mileage", pageView{Title: "Mileage", Me: me, Nav: "mileage", Notice: notice, Error: errMsg, Data: v})
}

func leftPad(s string, n int) string {
	for len(s) < n {
		s = "0" + s
	}
	return s
}

func mileageBack(base, period, notice string) string {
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

func (h *liveHandler) mileageAdd(w http.ResponseWriter, r *http.Request, m mileageAPI, period string) {
	f := mileageForm{Date: strings.TrimSpace(r.FormValue("date")), Distance: strings.TrimSpace(r.FormValue("distance")),
		From: strings.TrimSpace(r.FormValue("from")), To: strings.TrimSpace(r.FormValue("to")), Purpose: r.FormValue("purpose")}
	again := func(msg string) { h.mileagePage(w, r, m, period, "", msg, &f) }
	tenths, ok := parseTenths(f.Distance)
	switch {
	case mileageDate(f.Date) == "":
		again("Pick the day of the trip.")
		return
	case !ok:
		again("Write the distance as a number with at most one decimal, like 12.5.")
		return
	case len([]rune(f.From)) > mileageMaxPlace || len([]rune(f.To)) > mileageMaxPlace:
		again("From and to are up to 200 characters each.")
		return
	case f.Purpose == "":
		again("Pick what the trip was for.")
		return
	}
	err := m.AddTrip(r.Context(), coreclient.TripInput{Date: f.Date, Tenths: tenths, From: f.From, To: f.To, Purpose: f.Purpose})
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		again(mileageFriendly(err))
		return
	}
	redirect(w, mileageBack("/mileage", period, "added"))
}

func (h *liveHandler) mileageVoid(w http.ResponseWriter, r *http.Request, m mileageAPI, id, period string) {
	version, err := strconv.Atoi(r.FormValue("version"))
	if !mileageIDRE.MatchString(id) || err != nil || version < 1 {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	if err := m.VoidTrip(r.Context(), id, version); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.mileagePage(w, r, m, period, "", mileageFriendly(err), nil)
		return
	}
	redirect(w, mileageBack("/mileage", period, "voided"))
}

type mileagePersonRow struct {
	UserID, Name                   string
	Trips                          int
	Driven, Commute, Claim, Amount string
	Paid, Owed                     bool
}

type mileageTeamView struct {
	Off                     bool
	Period, End, Prev, Next string
	People                  []mileagePersonRow
	Claim, Amount           string
}

func (h *liveHandler) mileageTeamPage(w http.ResponseWriter, r *http.Request, m mileageAPI, period, notice, errMsg string) {
	_, me := h.state()
	p, people, err := m.MileageSummary(r.Context(), period)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		if mileageIsOff(err) {
			h.render(w, r, "mileageteam", pageView{Title: "Team mileage", Me: me, Nav: "mileage", Data: mileageTeamView{Off: true}})
			return
		}
		h.render(w, r, "message", pageView{Title: "Team mileage", Me: me, Nav: "mileage", Error: mileageFriendly(err)})
		return
	}
	v := mileageTeamView{Period: p.Start, End: p.End}
	v.Prev, v.Next = periodNeighbours(p.Start, p.End)
	var claim, amount int
	for _, x := range people {
		v.People = append(v.People, mileagePersonRow{UserID: x.UserID, Name: x.Name, Trips: x.Trips, Driven: tenthsText(x.Driven),
			Commute: tenthsText(x.Commute), Claim: tenthsText(x.Claim), Amount: moneyText(x.Amount), Paid: x.Paid,
			Owed: !x.Paid && x.Trips > 0})
		claim += x.Claim
		amount += x.Amount
	}
	v.Claim, v.Amount = tenthsText(claim), moneyText(amount)
	h.render(w, r, "mileageteam", pageView{Title: "Team mileage", Me: me, Nav: "mileage", Notice: notice, Error: errMsg, Data: v})
}

func (h *liveHandler) mileagePaid(w http.ResponseWriter, r *http.Request, m mileageAPI, period string) {
	user := r.FormValue("user")
	if !mileageIDRE.MatchString(user) || period == "" {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	if _, err := m.MarkMileagePaid(r.Context(), user, period); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.mileageTeamPage(w, r, m, period, "", mileageFriendly(err))
		return
	}
	redirect(w, mileageBack("/mileage/team", period, "paid"))
}

func (h *liveHandler) mileageExport(w http.ResponseWriter, r *http.Request, m mileageAPI, period string) {
	if period == "" {
		h.mileageTeamPage(w, r, m, "", "", "Pick a pay period.")
		return
	}
	data, err := m.ExportMileage(r.Context(), period)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.mileageTeamPage(w, r, m, period, "", mileageFriendly(err))
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", "text/csv; charset=utf-8")
	hd.Set("Content-Disposition", `attachment; filename="mileage-`+period+`.csv"`)
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

const mileagePeriodTmpl = `{{define "mperiod"}}<p class="crumbs">{{if .Prev}}<a href="?period={{.Prev}}">Earlier</a> · {{end}}<b>{{.Period}} to {{.End}}</b>{{if .Next}} · <a href="?period={{.Next}}">Later</a>{{end}}</p>{{end}}`

func init() {
	livePages["mileage"] = `{{define "content"}}{{$d := .Data}}<h1>Mileage</h1>
{{if $d.Off}}<p class="empty">Mileage is off on this server. When it runs, the trips you drive for work show here.</p>{{else}}
{{if $d.Admin}}<p><a href="/mileage/team?period={{$d.Period}}">Team mileage and the mileage file</a></p>{{end}}
{{template "mperiod" $d}}
<p class="hint">Paid at {{$d.Rate}} a {{$d.Unit}}. Your daily commute comes off each workday first.</p>
<section class="panel"><h2>Add a trip</h2>
<form class="record" method="post" action="/mileage/trips"><input type="hidden" name="period" value="{{$d.Period}}">
  <label>Day <input type="date" name="date" required max="{{$d.Today}}" value="{{$d.Form.Date}}"></label>
  <label>Distance ({{$d.Unit}}) <input name="distance" inputmode="decimal" pattern="\d{1,4}(\.\d)?" required value="{{$d.Form.Distance}}"></label>
  <label>From <input name="from" maxlength="200" value="{{$d.Form.From}}"></label>
  <label>To <input name="to" maxlength="200" value="{{$d.Form.To}}"></label>
  <label class="span2">For <select name="purpose" required><option value="">Pick one</option>{{range $d.Purposes}}<option{{if eq . $d.Form.Purpose}} selected{{end}}>{{.}}</option>{{end}}</select></label>
  <p><button type="submit">Save trip</button></p></form></section>
<section class="panel"><h2>Your trips</h2>
{{if $d.Rows}}<table><thead><tr><th>Day</th><th>From</th><th>To</th><th>For</th><th>Driven</th><th>Commute</th><th>Claim</th><th>Amount</th><th>State</th><th></th></tr></thead><tbody>
{{range $d.Rows}}<tr><td>{{.Date}}</td><td>{{.From}}</td><td>{{.To}}</td><td>{{.Purpose}}</td><td>{{.Distance}}</td><td>{{.Commute}}</td><td>{{.Claim}}</td><td>{{.Amount}}</td>
  <td><span class="pill {{if eq .Status "paid"}}confirmed{{else if eq .Status "submitted"}}active{{else}}archived{{end}}">{{.Status}}</span></td>
  <td>{{if .Open}}<form class="inline" method="post" action="/mileage/trips/{{.ID}}/void"><input type="hidden" name="period" value="{{$d.Period}}"><input type="hidden" name="version" value="{{.Version}}"><button type="submit" class="quiet">Withdraw</button></form>{{end}}</td></tr>
{{end}}</tbody></table>
<p>Driven {{$d.Driven}} {{$d.Unit}}, claimed {{$d.Claimed}} {{$d.Unit}}, <b>{{$d.Amount}}</b>.</p>{{else}}<p class="empty">No trips in this period.</p>{{end}}
</section>{{end}}{{end}}` + mileagePeriodTmpl
	livePages["mileageteam"] = `{{define "content"}}{{$d := .Data}}<div class="crumbs"><a href="/mileage">Mileage</a></div><h1>Team mileage</h1>
{{if $d.Off}}<p class="empty">Mileage is off on this server.</p>{{else}}
{{template "mperiod" $d}}
{{if $d.People}}<table><thead><tr><th>Name</th><th>Trips</th><th>Driven</th><th>Commute</th><th>Claim</th><th>Amount</th><th></th></tr></thead><tbody>
{{range $d.People}}<tr><td class="name">{{.Name}}</td><td>{{.Trips}}</td><td>{{.Driven}}</td><td>{{.Commute}}</td><td>{{.Claim}}</td><td>{{.Amount}}</td>
  <td>{{if .Paid}}<span class="pill confirmed">paid</span>{{else if .Owed}}<form class="inline" method="post" action="/mileage/team/paid"><input type="hidden" name="period" value="{{$d.Period}}"><input type="hidden" name="user" value="{{.UserID}}"><button type="submit">Mark paid</button></form>{{end}}</td></tr>
{{end}}</tbody></table>
<p>Claimed {{$d.Claim}}, <b>{{$d.Amount}}</b> in all.</p>{{else}}<p class="empty">No trips in this period.</p>{{end}}
<section class="panel"><h2>Mileage file</h2>
<p class="hint">A CSV file with every trip in the period, its commute, claim and amount, for your payroll or bookkeeping. Each one made is recorded.</p>
<form class="inline" method="post" action="/mileage/export"><input type="hidden" name="period" value="{{$d.Period}}"><button type="submit">Download mileage file</button></form>
</section>{{end}}{{end}}` + mileagePeriodTmpl
}

// mileageOffice is whether me does the office's mileage work, mirrored
// from the server only to show the team link: an admin, and in the
// construction build the front desk too.
func mileageOffice(me coreclient.Me) bool {
	return me.Role == "admin" || (me.Build == "construction" && me.Role == "front_desk")
}
