// Package propresident is the residents' web pages: their lease and what
// they owe, their repair requests, and asking for a repair. The core's
// resident layer signs them in with a code and hands each page who they
// are; this package never reads a cookie or an address.
package propresident

import (
	"bytes"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"newmill-platform/internal/modules/portal/portalweb"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
	"newmill-platform/internal/phiguard"
)

// Prefix is where the pages live, under the core's /portal/resident/.
const Prefix = "/portal/resident/property/"

// Handler is a page given the signed-in resident.
type Handler func(w http.ResponseWriter, r *http.Request, who propsvc.ResidentRef)

// Route is one page for the resident layer's Handle.
type Route struct {
	Pattern string
	Handler Handler
}

type pages struct{ svc *propsvc.Service }

// Routes are the resident pages over svc.
func Routes(svc *propsvc.Service) []Route {
	p := &pages{svc: svc}
	return []Route{
		{"GET " + Prefix + "home", p.home},
		{"GET " + Prefix + "requests", p.requests},
		{"POST " + Prefix + "requests", p.open},
	}
}

// Messages the pages show, chosen by a code in the address, never by text
// from it.
var notices = map[string]string{
	"opened":    "Your request was sent. The office will review it.",
	"emergency": "Your emergency was sent. Someone will be assigned now.",
	"invalid":   "That was not accepted. Check the fields and try again.",
}

var categories = []string{"plumbing", "electrical", "heating_cooling", "appliance", "structural", "pest", "other"}

var tmpl = template.Must(template.New("").Funcs(template.FuncMap{
	"money": money,
	"neg":   func(c int64) int64 { return -c },
	"date":  date,
	"dial":  dial,
	"words": words,
	"status": func(s property.RequestStatus) string {
		switch s {
		case property.Pending:
			return "Waiting for approval"
		case property.Open:
			return "Approved"
		case property.InProgress:
			return "Being worked on"
		}
		return words(string(s))
	},
}).Parse(`
{{define "nav"}}<p><a href="` + Prefix + `home">My lease</a> · <a href="` + Prefix + `requests">Repairs</a></p>{{end}}
{{define "out"}}<form method="post" action="/portal/resident/signout"><button>Sign out</button></form>{{end}}

{{define "home"}}{{template "nav"}}<h1>Hello, {{.FirstName}}</h1>
{{if .AfterHours}}<p>After-hours emergencies: <a href="tel:{{dial .AfterHours}}">{{.AfterHours}}</a></p>{{end}}
{{range .Leases}}<section class="field">
<h2>{{.PropertyName}}, unit {{.UnitLabel}}</h2>
<p>{{.Street}}{{if .City}}, {{.City}}{{end}}</p>
<p>Rent {{money .Lease.Rent.Cents}} a month, due on day {{.Lease.DueDay}}. Lease from {{date .Lease.Start}}{{if .Lease.End}} to {{date .Lease.End}}{{else}}, month to month{{end}}.</p>
{{if gt .Balance.Cents 0}}<p class="error">You owe {{money .Balance.Cents}}.</p>{{else if lt .Balance.Cents 0}}<p class="notice">You have a credit of {{money (neg .Balance.Cents)}}.</p>{{else}}<p class="notice">Nothing owed.</p>{{end}}
{{if .Charges}}<h3>Recent charges</h3><ul>{{range .Charges}}<li>{{date .DueOn}}: {{words (print .Kind)}}{{if .Period}} {{.Period}}{{end}}, {{money .Amount.Cents}}</li>{{end}}</ul>{{end}}
{{if .Payments}}<h3>Payments</h3><ul>{{range .Payments}}<li>{{date .CreatedAt}}: {{money .Amount.Cents}} by {{words (print .Method)}}{{if gt .Refunded.Cents 0}}, {{money .Refunded.Cents}} refunded{{end}}</li>{{end}}</ul>{{end}}
</section>{{end}}
{{template "out"}}{{end}}

{{define "requests"}}{{template "nav"}}<h1>Repairs</h1>
{{if .Notice}}<p class="notice" role="status">{{.Notice}}</p>{{end}}
{{if .AfterHours}}<p class="error">In an emergency (water, gas, fire, no heat in cold weather, a door that will not lock), also call <a href="tel:{{dial .AfterHours}}">{{.AfterHours}}</a>.</p>{{end}}
{{if .Requests}}<ul>{{range .Requests}}<li><strong>{{.Summary}}</strong> · {{status .Status}}{{if .ScheduledFor}} · scheduled {{date .ScheduledFor}}{{end}}{{if .DeclineReason}}<br>Declined: {{.DeclineReason}}{{end}}<br><span class="muted">Sent {{date .CreatedAt}}</span></li>{{end}}</ul>{{else}}<p class="muted">No repair requests yet.</p>{{end}}
<h2>Ask for a repair</h2>
<form method="post" action="` + Prefix + `requests" class="field">
{{if gt (len .Units) 1}}<label for="unit">Unit</label><select id="unit" name="unit_id" required>{{range .Units}}<option value="{{.ID}}">{{.Label}}</option>{{end}}</select>{{else}}{{range .Units}}<input type="hidden" name="unit_id" value="{{.ID}}">{{end}}{{end}}
<label for="category">What kind</label>
<select id="category" name="category">{{range .Categories}}<option value="{{.}}">{{words .}}</option>{{end}}</select>
<label for="summary">What needs fixing</label>
<input id="summary" name="summary" required maxlength="200">
<label for="details">Details (optional)</label>
<textarea id="details" name="details" rows="4" maxlength="2000"></textarea>
<label><input type="checkbox" name="emergency"> This is an emergency: water, gas, fire, no heat in cold weather, or a door that will not lock</label>
<button>Send</button>
</form>
{{template "out"}}{{end}}

{{define "error"}}<h1>{{.}}</h1><p><a href="` + Prefix + `home">My lease</a></p>{{end}}
`))

type unitOption struct{ ID, Label string }

type requestsView struct {
	Notice     string
	AfterHours string
	Requests   []property.Request
	Units      []unitOption
	Categories []string
}

func (p *pages) home(w http.ResponseWriter, r *http.Request, who propsvc.ResidentRef) {
	h, err := p.svc.ResidentHomePage(r.Context(), who)
	if err != nil {
		pageError(w, err)
		return
	}
	render(w, http.StatusOK, "My lease", "home", h)
}

func (p *pages) requests(w http.ResponseWriter, r *http.Request, who propsvc.ResidentRef) {
	h, err := p.svc.ResidentHomePage(r.Context(), who)
	if err != nil {
		pageError(w, err)
		return
	}
	list, err := p.svc.ResidentRequests(r.Context(), who)
	if err != nil {
		pageError(w, err)
		return
	}
	v := requestsView{Notice: notices[r.URL.Query().Get("notice")], AfterHours: h.AfterHours, Requests: list, Categories: categories}
	for _, l := range h.Leases {
		v.Units = append(v.Units, unitOption{ID: l.Lease.UnitID, Label: l.PropertyName + ", unit " + l.UnitLabel})
	}
	render(w, http.StatusOK, "Repairs", "requests", v)
}

func (p *pages) open(w http.ResponseWriter, r *http.Request, who propsvc.ResidentRef) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if r.ParseForm() != nil {
		http.Redirect(w, r, Prefix+"requests?notice=invalid", http.StatusSeeOther)
		return
	}
	f := func(k string) string { return strings.TrimSpace(r.PostForm.Get(k)) }
	in := propsvc.PortalRequestInput{UnitID: f("unit_id"), Category: property.Category(f("category")), Summary: f("summary"),
		Details: f("details"), Emergency: r.PostForm.Get("emergency") != ""}
	q, err := p.svc.ResidentOpenRequest(r.Context(), who, in)
	switch {
	case err == nil && q.Emergency:
		http.Redirect(w, r, Prefix+"requests?notice=emergency", http.StatusSeeOther)
	case err == nil:
		http.Redirect(w, r, Prefix+"requests?notice=opened", http.StatusSeeOther)
	case phiguard.ClientOf(err).Code == phiguard.ErrInvalid:
		http.Redirect(w, r, Prefix+"requests?notice=invalid", http.StatusSeeOther)
	default:
		pageError(w, err)
	}
}

func render(w http.ResponseWriter, status int, title, name string, data any) {
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		http.Error(w, "internal", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if err := portalweb.RenderShellStatus(w, status, portalweb.ShellPage{Title: title, Main: template.HTML(buf.String())}); err != nil {
		http.Error(w, "internal", http.StatusInternalServerError)
	}
}

// pageError shows a code-only message: a resident who may no longer use
// the portal sees the same page whatever the reason.
func pageError(w http.ResponseWriter, err error) {
	switch phiguard.ClientOf(err).Code {
	case phiguard.ErrForbidden, phiguard.ErrNotFound:
		render(w, http.StatusForbidden, "My lease", "error", "Your lease is not active here. Contact the office.")
	default:
		render(w, http.StatusInternalServerError, "My lease", "error", "Something went wrong. Try again.")
	}
}

// money shows whole cents as US dollars, such as $1,500.00.
func money(cents int64) string {
	neg := cents < 0
	if neg {
		cents = -cents
	}
	whole, frac := cents/100, cents%100
	s := []byte{}
	w := []byte(strconv.FormatInt(whole, 10))
	for i, c := range w {
		if i > 0 && (len(w)-i)%3 == 0 {
			s = append(s, ',')
		}
		s = append(s, c)
	}
	out := "$" + string(s) + "." + string([]byte{byte('0' + frac/10), byte('0' + frac%10)})
	if neg {
		return "-" + out
	}
	return out
}

func words(s string) string {
	s = strings.ReplaceAll(s, "_", " ")
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// date shows a calendar date; a nil time shows nothing.
func date(v any) string {
	switch t := v.(type) {
	case time.Time:
		return t.UTC().Format("Jan 2, 2006")
	case *time.Time:
		if t != nil {
			return t.UTC().Format("Jan 2, 2006")
		}
	}
	return ""
}

// dial is a phone number as a tel: link wants it: a leading + and digits.
func dial(s string) string {
	var b strings.Builder
	for i, r := range strings.TrimSpace(s) {
		if r >= '0' && r <= '9' || r == '+' && i == 0 {
			b.WriteRune(r)
		}
	}
	return b.String()
}
