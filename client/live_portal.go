//go:build !assembly || m_portal

package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"newmill-platform/client/coreclient"
)

// The Portal page: the requests from the public booking page. It asks the
// server's portal routes, which answer only while the server runs the
// portal; when they answer 404 the page says the portal is off. The server
// decides who may do what; the page only hides what a role cannot use.
// Intake moved to the forms module (plan v2): a form for a customer to fill
// in and sign from home is sent from Forms, which shares the made-link
// helpers below.

//go:embed ui/portal.js
var portalJS []byte

// portalAPI is what the Portal page asks of the server.
// *coreclient.Client implements it; tests use a fake.
type portalAPI interface {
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
		h.portalPage(w, r, p, portalMessages[q.Get("notice")], portalMessages[q.Get("error")])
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

type bookingRow struct {
	coreclient.PortalBookingRequest
	Staff string
	Type  string
}

type portalView struct {
	Off         bool
	CanBookings bool
	Clients     []coreclient.ClientSummary
	Bookings    []bookingRow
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

func (h *liveHandler) portalPage(w http.ResponseWriter, r *http.Request, p portalAPI, notice, errMsg string) {
	ctx := r.Context()
	_, me := h.state()
	v := portalView{CanBookings: me.Role == "admin" || me.Role == "front_desk"}
	page := pageView{Title: "Portal", Me: me, Nav: "portal", Notice: notice, Error: errMsg, Data: &v}
	if !v.CanBookings {
		h.render(w, r, "portal", page)
		return
	}
	reqs, err := p.PortalBookingRequests(ctx, "pending")
	if err != nil {
		if portalOffErr(err) {
			v.Off = true
			h.render(w, r, "portal", page)
			return
		}
		h.fail(w, r, err)
		return
	}
	clients, err := h.api.Clients(ctx)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	sort.SliceStable(clients, func(i, j int) bool { return clients[i].FullName() < clients[j].FullName() })
	v.Clients = clients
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
	h.render(w, r, "portal", page)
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

func init() {
	livePages["portal"] = `{{define "content"}}{{$d := .Data}}<h1>Portal</h1>
{{if $d.Off}}<p class="empty">The portal is off on this server. When it runs, appointment requests show here.</p>{{else}}
<p class="hint">To send a customer a form to fill in and sign from home, open it in Forms and make a link there.</p>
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
