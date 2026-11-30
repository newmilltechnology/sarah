//go:build !assembly || m_portal

package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"newmill-platform/client/coreclient"
)

// The Portal page: intake links, the answers clients sent through them, and
// the requests from the public booking page. It asks the server's portal
// routes, which answer only while the server runs the portal; when they
// answer 404 the page says the portal is off. The server decides who may do
// what; the page only hides what a role cannot use. The intake links and
// answers sections are the clinical layer's (plan v2) and keep their wording;
// the requests section is the neutral portal's.

//go:embed ui/portal.js
var portalJS []byte

// portalAPI is what the Portal page asks of the server.
// *coreclient.Client implements it; tests use a fake.
type portalAPI interface {
	PortalForms(ctx context.Context) ([]coreclient.PortalForm, error)
	MakePortalLink(ctx context.Context, clientID, formID string, days int) (coreclient.PortalLink, error)
	PortalLinks(ctx context.Context, clientID string) ([]coreclient.PortalLinkStatus, error)
	RevokePortalLink(ctx context.Context, linkID string) error
	PortalSubmissions(ctx context.Context, clientID string) ([]coreclient.PortalSubmissionStatus, error)
	PortalSubmission(ctx context.Context, id string) (coreclient.PortalSubmission, error)
	PortalBookingRequests(ctx context.Context, status string) ([]coreclient.PortalBookingRequest, error)
	ConfirmPortalBooking(ctx context.Context, id, customerID string) (coreclient.PortalBookingRequest, error)
	DeclinePortalBooking(ctx context.Context, id string) error
}

var _ portalAPI = (*coreclient.Client)(nil)

// Messages the page shows, chosen by a code in the address, never by text
// from it.
var portalMessages = map[string]string{
	"slot":     "That time is no longer open: something was booked there since the request came in. Decline the request, or contact the person to find another time.",
	"decided":  "Someone has already confirmed or declined that request.",
	"customer": "That customer cannot be booked: check they are active and that you may book for them.",
	"revoked":  "The link is closed. It will not open again.",
	"booked":   "Confirmed. The appointment is on the schedule.",
	"declined": "Declined.",
	"failed":   "The server could not do that.",
}

// portalOff is the page's text when the server does not run the portal.
const portalOff = "The portal is off on this server."

func (h *liveHandler) portalAPI() (portalAPI, bool) {
	p, ok := h.api.(portalAPI)
	return p, ok
}

// portalRoutes serves everything under /portal.
func (h *liveHandler) portalRoutes(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if path == "/portal/copy.js" {
		serveBytes(w, r, "text/javascript; charset=utf-8", portalJS)
		return
	}
	p, ok := h.portalAPI()
	if !ok {
		_, me := h.state()
		h.render(w, r, "message", pageView{Title: "Portal", Me: me, Nav: "portal", Error: portalOff})
		return
	}
	switch {
	case path == "/portal" && r.Method != http.MethodPost:
		q := r.URL.Query()
		h.portalPage(w, r, p, q.Get("client"), h.takeMadeLink(q.Get("made"), q.Get("client")), portalMessages[q.Get("notice")], portalMessages[q.Get("error")])
	case path == "/portal/links" && r.Method == http.MethodPost:
		h.portalMakeLink(w, r, p)
	case strings.HasPrefix(path, "/portal/links/") && strings.HasSuffix(path, "/revoke") && r.Method == http.MethodPost:
		h.portalRevoke(w, r, p, strings.TrimSuffix(strings.TrimPrefix(path, "/portal/links/"), "/revoke"))
	case strings.HasPrefix(path, "/portal/submissions/") && r.Method != http.MethodPost:
		h.portalAnswers(w, r, p, strings.TrimPrefix(path, "/portal/submissions/"))
	case strings.HasPrefix(path, "/portal/bookings/") && r.Method == http.MethodPost:
		h.portalDecide(w, r, p, strings.TrimPrefix(path, "/portal/bookings/"))
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

// portalOffErr reports whether err means the server does not run the
// portal.
func portalOffErr(err error) bool {
	var api *coreclient.APIError
	return errors.As(err, &api) && api.Status == http.StatusNotFound
}

// portalLinksOff is the page's text when the server runs the portal's
// staff side but not its public pages, so a link made could not open.
const portalLinksOff = "The portal's public pages are off on this server, so a link made now could not open. When they run, links can be made here."

// portalLinksOffErr reports whether err is the server's portal_off answer
// to making a link.
func portalLinksOffErr(err error) bool {
	var api *coreclient.APIError
	return errors.As(err, &api) && api.Status == http.StatusServiceUnavailable && api.Code == "portal_off"
}

type madeLink struct {
	Address string
	Expires string
	LinkID  string
	// Gone is set when the page was asked for a made link that has already
	// been shown, has expired or was never held: the page says so quietly.
	Gone bool
}

// A made link's address waits here, in this window process's memory only,
// between the POST that made it and the one GET that shows it (post,
// redirect, get). The redirect carries a random one-time id, never the
// address. The first GET takes it out; one never shown expires.
const madeLinkTTL = 2 * time.Minute

type heldLink struct {
	owner    *liveHandler
	userID   string
	clientID string
	link     madeLink
	expires  time.Time
}

var (
	madeMu   sync.Mutex
	madeHeld = map[string]heldLink{}
)

// sweepMadeLinks drops expired entries; madeMu must be held.
func sweepMadeLinks(now time.Time) {
	for id, e := range madeHeld {
		if !now.Before(e.expires) {
			delete(madeHeld, id)
		}
	}
}

// holdMadeLink keeps link for one showing and returns its one-time id.
func (h *liveHandler) holdMadeLink(userID, clientID string, link madeLink) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id := hex.EncodeToString(b)
	now := h.clock()
	madeMu.Lock()
	defer madeMu.Unlock()
	sweepMadeLinks(now)
	madeHeld[id] = heldLink{owner: h, userID: userID, clientID: clientID, link: link, expires: now.Add(madeLinkTTL)}
	return id, nil
}

// takeMadeLink returns the link held under id for this window, signed-in
// user and client, and forgets it. An id given but not held (shown already,
// expired, never made) gives the quiet note and no address; no id gives nil.
func (h *liveHandler) takeMadeLink(id, clientID string) *madeLink {
	if id == "" {
		return nil
	}
	gone := &madeLink{Gone: true}
	if _, err := hex.DecodeString(id); err != nil || len(id) != 32 {
		return gone
	}
	_, me := h.state()
	now := h.clock()
	madeMu.Lock()
	defer madeMu.Unlock()
	sweepMadeLinks(now)
	e, ok := madeHeld[id]
	if !ok || e.owner != h {
		return gone
	}
	delete(madeHeld, id)
	if e.userID != me.UserID || e.clientID != clientID {
		return gone
	}
	link := e.link
	return &link
}

type linkRow struct {
	coreclient.PortalLinkStatus
	FormName string
	Pill     string
	// Unreachable is set on an open link while the server says its portal's
	// public pages are off: the page notes it quietly.
	Unreachable bool
}

type subRow struct {
	coreclient.PortalSubmissionStatus
	FormName string
}

type bookingRow struct {
	coreclient.PortalBookingRequest
	Staff string
	Type  string
}

type portalView struct {
	Off         bool
	CanLinks    bool
	CanAnswers  bool
	CanBookings bool
	Clients     []coreclient.ClientSummary
	Client      *coreclient.ClientSummary
	Forms       []coreclient.PortalForm
	Links       []linkRow
	Subs        []subRow
	Made        *madeLink
	Bookings    []bookingRow
}

func formName(forms []coreclient.PortalForm, id string) string {
	for _, f := range forms {
		if f.ID == id {
			return f.Name + " (version " + strconv.Itoa(f.Version) + ")"
		}
	}
	return "Form no longer listed"
}

// linkUnreachable reports whether link s is open while the server says its
// portal's public pages are off. A server that does not say is taken as on.
func linkUnreachable(s coreclient.PortalLinkStatus) bool {
	return s.State == "open" && s.PublicOn != nil && !*s.PublicOn
}

// statePill is the existing pill colour for a link's state.
func statePill(state string) string {
	switch state {
	case "open":
		return "active"
	case "used":
		return "confirmed"
	default:
		return "archived"
	}
}

func (h *liveHandler) portalPage(w http.ResponseWriter, r *http.Request, p portalAPI, clientID string, made *madeLink, notice, errMsg string) {
	ctx := r.Context()
	_, me := h.state()
	v := portalView{
		CanLinks:    me.Role == "admin" || me.Role == "front_desk",
		CanAnswers:  me.Role == "admin" || me.Role == "clinician",
		CanBookings: me.Role == "admin" || me.Role == "front_desk",
		Made:        made,
	}
	page := pageView{Title: "Portal", Me: me, Nav: "portal", Notice: notice, Error: errMsg, Data: &v}
	forms, err := p.PortalForms(ctx)
	if err != nil {
		if portalOffErr(err) {
			v.Off = true
			h.render(w, r, "portal", page)
			return
		}
		h.fail(w, r, err)
		return
	}
	v.Forms = forms
	clients, err := h.api.Clients(ctx)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	sort.SliceStable(clients, func(i, j int) bool { return clients[i].FullName() < clients[j].FullName() })
	v.Clients = clients
	for i := range clients {
		if clients[i].ID == clientID {
			v.Client = &clients[i]
		}
	}
	if v.Client != nil {
		if v.CanLinks {
			links, err := p.PortalLinks(ctx, v.Client.ID)
			if err != nil && !h.signedOutOn(err) {
				page.Error = friendly(err)
			} else if err != nil {
				h.fail(w, r, err)
				return
			}
			for i := len(links) - 1; i >= 0; i-- {
				v.Links = append(v.Links, linkRow{PortalLinkStatus: links[i], FormName: formName(forms, links[i].FormID), Pill: statePill(links[i].State),
					Unreachable: linkUnreachable(links[i])})
			}
		}
		subs, err := p.PortalSubmissions(ctx, v.Client.ID)
		switch {
		case err == nil:
			for i := len(subs) - 1; i >= 0; i-- {
				v.Subs = append(v.Subs, subRow{PortalSubmissionStatus: subs[i], FormName: formName(forms, subs[i].FormID)})
			}
		case h.signedOutOn(err):
			h.fail(w, r, err)
			return
		default:
			// A clinician off the care team may not list them: say so.
			if page.Error == "" {
				page.Error = friendly(err)
			}
		}
	}
	if v.CanBookings {
		reqs, err := p.PortalBookingRequests(ctx, "pending")
		if err != nil {
			h.fail(w, r, err)
			return
		}
		names := map[string]string{}
		if staff, err := h.api.Staff(ctx); err == nil {
			for _, s := range staff {
				names[s.ID] = s.DisplayName
			}
		}
		types := map[string]string{}
		if list, err := h.api.AppointmentTypes(ctx); err == nil {
			for _, t := range list {
				types[t.ID] = t.Name
			}
		}
		for _, q := range reqs {
			v.Bookings = append(v.Bookings, bookingRow{PortalBookingRequest: q, Staff: names[q.StaffID], Type: types[q.AppointmentTypeID]})
		}
	}
	h.render(w, r, "portal", page)
}

func (h *liveHandler) portalMakeLink(w http.ResponseWriter, r *http.Request, p portalAPI) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	clientID := strings.TrimSpace(r.FormValue("client_id"))
	formID := strings.TrimSpace(r.FormValue("form_id"))
	days := 0
	if d := strings.TrimSpace(r.FormValue("days")); d != "" {
		n, err := strconv.Atoi(d)
		if err != nil || n < 1 || n > 30 {
			h.portalPage(w, r, p, clientID, nil, "", "Days must be a whole number from 1 to 30, or empty for the clinic's default.")
			return
		}
		days = n
	}
	link, err := p.MakePortalLink(r.Context(), clientID, formID, days)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		msg := friendly(err)
		if portalLinksOffErr(err) {
			msg = portalLinksOff
		}
		h.portalPage(w, r, p, clientID, nil, "", msg)
		return
	}
	address := link.URL
	if address == "" {
		address = link.Path
	}
	// The link's address is shown on one page only: it is held in memory
	// for one GET and is never in the window's address, history, a cookie
	// or any file. The redirect stops a refresh from making a second link.
	_, me := h.state()
	made := madeLink{Address: address, Expires: link.ExpiresAt.In(h.loc).Format("2 Jan 2006 15:04"), LinkID: link.LinkID}
	back := "/portal?client=" + url.QueryEscape(clientID)
	id, err := h.holdMadeLink(me.UserID, clientID, made)
	if err != nil {
		// No random id: the link exists but cannot be shown safely.
		redirect(w, back+"&error=failed")
		return
	}
	redirect(w, back+"&made="+id)
}

func (h *liveHandler) portalRevoke(w http.ResponseWriter, r *http.Request, p portalAPI, linkID string) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	back := "/portal?client=" + url.QueryEscape(r.FormValue("client_id"))
	if err := p.RevokePortalLink(r.Context(), linkID); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		redirect(w, back+"&error=failed")
		return
	}
	redirect(w, back+"&notice=revoked")
}

func (h *liveHandler) portalDecide(w http.ResponseWriter, r *http.Request, p portalAPI, rest string) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	id, action, ok := strings.Cut(rest, "/")
	if !ok || id == "" {
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	var err error
	notice := ""
	switch action {
	case "confirm":
		_, err = p.ConfirmPortalBooking(r.Context(), id, strings.TrimSpace(r.FormValue("customer_id")))
		notice = "booked"
	case "decline":
		err = p.DeclinePortalBooking(r.Context(), id)
		notice = "declined"
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	if err == nil {
		redirect(w, "/portal?notice="+notice)
		return
	}
	if h.signedOutOn(err) {
		h.fail(w, r, err)
		return
	}
	var api *coreclient.APIError
	code := "failed"
	if errors.As(err, &api) {
		switch {
		case api.Status == http.StatusConflict && action == "confirm":
			code = "slot"
		case api.Status == http.StatusConflict:
			code = "decided"
		case api.Status == http.StatusBadRequest:
			code = "customer"
		}
	}
	redirect(w, "/portal?error="+code)
}

type answerRow struct {
	Label, Value string
}

type answersView struct {
	Sub      coreclient.PortalSubmission
	FormName string
	Rows     []answerRow
	ClientID string
}

func (h *liveHandler) portalAnswers(w http.ResponseWriter, r *http.Request, p portalAPI, id string) {
	ctx := r.Context()
	_, me := h.state()
	sub, err := p.PortalSubmission(ctx, id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	forms, err := p.PortalForms(ctx)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	v := answersView{Sub: sub, FormName: formName(forms, sub.FormID), ClientID: sub.ClientID}
	seen := map[string]bool{}
	for _, f := range forms {
		if f.ID != sub.FormID {
			continue
		}
		for _, fd := range f.Fields {
			seen[fd.Key] = true
			val, ok := sub.Answers[fd.Key]
			if !ok {
				val = ""
			}
			v.Rows = append(v.Rows, answerRow{Label: fd.Label, Value: val})
		}
	}
	var extra []string
	for k := range sub.Answers {
		if !seen[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	for _, k := range extra {
		v.Rows = append(v.Rows, answerRow{Label: k, Value: sub.Answers[k]})
	}
	h.render(w, r, "portal_answers", pageView{Title: "Intake answers", Me: me, Nav: "portal", Data: v})
}

func init() {
	livePages["portal"] = `{{define "content"}}{{$d := .Data}}<h1>Portal</h1>
{{if $d.Off}}<p class="empty">The portal is off on this server. When it runs, intake links, answers and appointment requests show here.</p>{{else}}
<script src="/portal/copy.js" defer></script>
<section class="panel">
  <h2>Client</h2>
  <form class="inline" method="get" action="/portal">
    <select name="client"><option value="">Pick a client</option>{{range $d.Clients}}<option value="{{.ID}}"{{if $d.Client}}{{if eq .ID $d.Client.ID}} selected{{end}}{{end}}>{{.Label}}</option>{{end}}</select>
    <button type="submit" class="quiet">Show</button>
  </form>
</section>
{{with $d.Made}}{{if .Gone}}<p class="hint">The new link was shown once and cannot be shown again. To send it again, make a new link.</p>{{else}}<section class="panel">
  <h2>New intake link</h2>
  <p>Copy it now and send it to the client the way the clinic usually does. It is shown only this once; if it is lost, close it and make a new one.</p>
  <form class="record" method="get" action="/portal"><label class="span2">Link <textarea id="portal-link" rows="2" readonly>{{.Address}}</textarea></label></form>
  <p><button type="button" data-copy="portal-link">Copy link</button> Open until {{.Expires}}.</p>
</section>{{end}}{{end}}
{{if $d.Client}}<div class="panels">
{{if $d.CanLinks}}<section class="panel">
  <h2>Intake links</h2>
  {{if $d.Forms}}<form class="inline" method="post" action="/portal/links">
    <input type="hidden" name="client_id" value="{{$d.Client.ID}}">
    <select name="form_id">{{range $d.Forms}}<option value="{{.ID}}">{{.Name}} (version {{.Version}})</option>{{end}}</select>
    <input name="days" type="number" min="1" max="30" placeholder="days">
    <button type="submit">Make link</button>
  </form>{{else}}<p class="empty">The clinic has no intake forms yet.</p>{{end}}
  {{if $d.Links}}<table><thead><tr><th>Form</th><th>Made</th><th>Open until</th><th>State</th><th></th></tr></thead><tbody>
  {{range $d.Links}}<tr><td>{{.FormName}}</td><td>{{stamp .CreatedAt}}</td><td>{{stamp .ExpiresAt}}</td><td><span class="pill {{.Pill}}">{{.State}}</span>{{if .Unreachable}}<br><span class="hint">Not reachable until the portal's public pages are turned on on this server.</span>{{end}}</td>
    <td>{{if eq .State "open"}}<form class="inline" method="post" action="/portal/links/{{.LinkID}}/revoke"><input type="hidden" name="client_id" value="{{$d.Client.ID}}"><button type="submit" class="quiet">Close link</button></form>{{end}}</td></tr>
  {{end}}</tbody></table>{{else}}<p class="empty">No links for this client yet.</p>{{end}}
</section>{{end}}
<section class="panel">
  <h2>Forms sent back</h2>
  {{if $d.Subs}}<table><thead><tr><th>Form</th><th>Sent</th><th></th></tr></thead><tbody>
  {{range $d.Subs}}<tr><td>{{.FormName}}</td><td>{{stamp .SubmittedAt}}</td><td>{{if $d.CanAnswers}}<a class="button" href="/portal/submissions/{{.ID}}">Read answers</a>{{else}}<span class="pill confirmed">received</span>{{end}}</td></tr>
  {{end}}</tbody></table>{{else}}<p class="empty">Nothing sent back yet.</p>{{end}}
</section>
</div>{{end}}
{{if $d.CanBookings}}<section class="panel">
  <h2>Appointment requests</h2>
  {{if $d.Bookings}}<table><thead><tr><th>Time asked for</th><th>With</th><th>From</th><th>Confirm for a customer</th><th></th></tr></thead><tbody>
  {{range $d.Bookings}}<tr><td>{{day .Start}} {{clock .Start}} to {{clock .End}}{{if .Type}}<br><span class="hint">{{.Type}}</span>{{end}}</td><td>{{.Staff}}</td>
    <td>{{.RequesterName}}<br><span class="hint">{{.RequesterContact}}</span></td>
    <td><form class="inline" method="post" action="/portal/bookings/{{.ID}}/confirm"><select name="customer_id" required><option value="">Pick a customer</option>{{range $d.Clients}}<option value="{{.ID}}">{{.Label}}</option>{{end}}</select> <button type="submit">Confirm</button></form></td>
    <td><form class="inline" method="post" action="/portal/bookings/{{.ID}}/decline"><button type="submit" class="quiet">Decline</button></form></td></tr>
  {{end}}</tbody></table>{{else}}<p class="empty">No requests waiting.</p>{{end}}
</section>{{end}}
{{end}}{{end}}`
	livePages["portal_answers"] = `{{define "content"}}{{$d := .Data}}<div class="crumbs"><a href="/portal?client={{$d.ClientID}}">Portal</a></div>
<h1>Intake answers</h1>
<section class="panel">
  <h2>{{$d.FormName}}</h2>
  <p class="hint">Sent {{stamp $d.Sub.SubmittedAt}}. Read only: what the client sent.</p>
  <dl class="details">
  {{range $d.Rows}}<dt>{{.Label}}</dt><dd>{{if .Value}}{{.Value}}{{else}}<span class="hint">no answer</span>{{end}}</dd>
  {{end}}</dl>
</section>{{end}}`
}

// forgetMadeLinks drops every link held for this window, so one made
// before a sign-out or lock is never shown to whoever signs in next.
func (h *liveHandler) forgetMadeLinks() {
	madeMu.Lock()
	defer madeMu.Unlock()
	for id, e := range madeHeld {
		if e.owner == h {
			delete(madeHeld, id)
		}
	}
}
