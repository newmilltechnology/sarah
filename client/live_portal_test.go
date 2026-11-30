//go:build !assembly || m_portal

package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"newmill-platform/client/coreclient"
)

const (
	fakeRequest = "6c6c6c6c-0000-4000-8000-0000000000b2"
)

// portalFake is the window's fake server with the portal routes on.
type portalFake struct {
	*fakeAPI
	off        bool
	confirmErr error
}

func (p *portalFake) RevokePortalLink(ctx context.Context, linkID string) error {
	p.log("revoke:" + linkID)
	return nil
}
func (p *portalFake) PortalBookingRequests(ctx context.Context, status string) ([]coreclient.PortalBookingRequest, error) {
	if p.off {
		return nil, &coreclient.APIError{Status: 404, Code: "not_found"}
	}
	start := time.Date(2026, 11, 25, 15, 0, 0, 0, time.UTC)
	return []coreclient.PortalBookingRequest{{ID: fakeRequest, StaffID: fakeClinician, AppointmentTypeID: fakeType, Start: start, End: start.Add(50 * time.Minute),
		RequesterName: "SYNTH Requester", RequesterContact: "SYNTH-requester@example.invalid", Status: "pending"}}, nil
}
func (p *portalFake) ConfirmPortalBooking(ctx context.Context, id, customerID string) (coreclient.PortalBookingRequest, error) {
	p.log("confirm:" + id + ":" + customerID)
	return coreclient.PortalBookingRequest{}, p.confirmErr
}
func (p *portalFake) DeclinePortalBooking(ctx context.Context, id string) error {
	p.log("decline:" + id)
	return nil
}

// signedInPortal signs a window in over a portal fake.
func signedInPortal(t *testing.T, role string) (*liveHandler, *portalFake) {
	t.Helper()
	p := &portalFake{fakeAPI: &fakeAPI{role: role}}
	h := newLiveHandler(p, time.UTC)
	h.clock = func() time.Time { return time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC) }
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	if rec := send(h, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}}); rec.Header().Get("Location") != "/" {
		t.Fatalf("sign-in went to %q", rec.Header().Get("Location"))
	}
	return h, p
}

func TestPortalPageOff(t *testing.T) {
	// A server whose portal routes answer 404.
	h, p := signedInPortal(t, "admin")
	p.off = true
	rec := send(h, http.MethodGet, "/portal", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "portal is off") || strings.Contains(rec.Body.String(), "Appointment requests") {
		t.Fatalf("off page = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `href="/portal">Portal</a>`) {
		t.Fatal("no nav link")
	}
	// A window built against an API with no portal calls at all.
	hp, _ := signedIn(t, "admin")
	if body := send(hp, http.MethodGet, "/portal", nil).Body.String(); !strings.Contains(body, "portal is off") {
		t.Fatal("no-portal API not shown as off")
	}
}

func TestPortalBookingDecisions(t *testing.T) {
	h, p := signedInPortal(t, "admin")
	p.confirmErr = &coreclient.APIError{Status: 409, Code: "invalid"}
	rec := send(h, http.MethodPost, "/portal/bookings/"+fakeRequest+"/confirm", url.Values{"customer_id": {fakeClient}})
	if loc := rec.Header().Get("Location"); loc != "/portal?error=slot" {
		t.Fatalf("slot taken went to %q", loc)
	}
	body := send(h, http.MethodGet, "/portal?error=slot", nil).Body.String()
	if !strings.Contains(body, "That time is no longer open") || !strings.Contains(body, `class="error"`) {
		t.Fatal("the 409 is not shown clearly")
	}
	p.confirmErr = &coreclient.APIError{Status: 400, Code: "invalid"}
	if loc := send(h, http.MethodPost, "/portal/bookings/"+fakeRequest+"/confirm", url.Values{"customer_id": {fakeClient}}).Header().Get("Location"); loc != "/portal?error=customer" {
		t.Fatalf("bad client went to %q", loc)
	}
	p.confirmErr = nil
	if rec := send(h, http.MethodPost, "/portal/bookings/"+fakeRequest+"/confirm", url.Values{"customer_id": {fakeClient}}); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/portal?notice=booked" {
		t.Fatalf("confirm = %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := send(h, http.MethodPost, "/portal/bookings/"+fakeRequest+"/decline", url.Values{}); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/portal?notice=declined" {
		t.Fatalf("decline = %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := send(h, http.MethodPost, "/portal/bookings/"+fakeRequest+"/other", url.Values{}); rec.Code != 404 {
		t.Fatal("unknown action")
	}
	// An unknown message code shows nothing.
	if body := send(h, http.MethodGet, "/portal?error=SYNTH<script>", nil).Body.String(); strings.Contains(body, "SYNTH<script>") || strings.Contains(body, "SYNTH&lt;script") {
		t.Fatal("text from the address shown")
	}
	calls := strings.Join(p.calls, ",")
	if !strings.Contains(calls, "confirm:"+fakeRequest+":"+fakeClient) || !strings.Contains(calls, "decline:"+fakeRequest) {
		t.Fatalf("calls = %s", calls)
	}
}

func TestPortalScript(t *testing.T) {
	h, _ := signedInPortal(t, "front_desk")
	rec := send(h, http.MethodGet, "/portal/copy.js", nil)
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/javascript") || !strings.Contains(rec.Body.String(), "clipboard") {
		t.Fatalf("copy.js = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "http") || strings.Contains(rec.Body.String(), "localStorage") {
		t.Fatal("the script reaches out or stores something")
	}
	signedOut := newLiveHandler(&portalFake{fakeAPI: &fakeAPI{role: "admin"}}, time.UTC)
	if loc := send(signedOut, http.MethodGet, "/portal", nil).Header().Get("Location"); loc != "/signin" {
		t.Fatal("the portal page is open while signed out")
	}
}

func TestSignOutForgetsHeldLinks(t *testing.T) {
	h := &liveHandler{clock: time.Now}
	other := &liveHandler{clock: time.Now}
	id, err := h.holdMadeLink("SYNTH-user", "SYNTH-client", madeLink{})
	if err != nil {
		t.Fatal(err)
	}
	keep, err := other.holdMadeLink("SYNTH-user", "SYNTH-client", madeLink{})
	if err != nil {
		t.Fatal(err)
	}
	h.setPhase(liveSignedOut, coreclient.Me{})
	madeMu.Lock()
	_, stillMine := madeHeld[id]
	_, stillOther := madeHeld[keep]
	delete(madeHeld, keep)
	madeMu.Unlock()
	if stillMine {
		t.Error("a held link survived sign-out")
	}
	if !stillOther {
		t.Error("another window's held link was dropped")
	}
}

// The Portal page shows the waiting requests and points to Forms for
// sending a form; it offers no intake links of its own.
func TestPortalPageRequestsOnly(t *testing.T) {
	h, _ := signedInPortal(t, "front_desk")
	body := send(h, http.MethodGet, "/portal", nil).Body.String()
	if !strings.Contains(body, "Appointment requests") || !strings.Contains(body, "SYNTH Requester") || !strings.Contains(body, "open it in Forms") {
		t.Fatal("the portal page lacks its requests or the pointer to Forms")
	}
	if strings.Contains(body, "Intake links") || strings.Contains(body, "Make link") {
		t.Fatal("the portal page still offers intake links")
	}
	if rec := send(h, http.MethodPost, "/portal/links", url.Values{"client_id": {fakeClient}}); rec.Code != http.StatusNotFound {
		t.Fatalf("old make-link route = %d", rec.Code)
	}
}
