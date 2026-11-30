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
	fakeForm    = "6c6c6c6c-0000-4000-8000-0000000000f1"
	fakeLink    = "6c6c6c6c-0000-4000-8000-0000000000b1"
	fakeRequest = "6c6c6c6c-0000-4000-8000-0000000000b2"
	fakeSub     = "6c6c6c6c-0000-4000-8000-0000000000b3"
	fakeAddress = "https://127.0.0.1:8444/portal/intake/SYNTH-ref.SYNTH-token"
)

// portalFake is the window's fake server with the portal routes on.
type portalFake struct {
	*fakeAPI
	off        bool
	linksOff   bool // the server runs the staff side but not the public pages
	confirmErr error
}

func (p *portalFake) PortalForms(ctx context.Context) ([]coreclient.PortalForm, error) {
	if p.off {
		return nil, &coreclient.APIError{Status: 404, Code: "not_found"}
	}
	return []coreclient.PortalForm{{ID: fakeForm, Name: "SYNTH Sample intake", Version: 1, Fields: []coreclient.PortalFormField{
		{Key: "reason", Label: "SYNTH What brings you in?", Kind: "longtext", Required: true},
		{Key: "prior", Label: "SYNTH Seen a therapist before?", Kind: "yesno"},
	}}}, nil
}
func (p *portalFake) MakePortalLink(ctx context.Context, clientID, formID string, days int) (coreclient.PortalLink, error) {
	p.log("link:" + clientID + ":" + formID)
	if p.linksOff {
		return coreclient.PortalLink{}, &coreclient.APIError{Status: 503, Code: "portal_off"}
	}
	return coreclient.PortalLink{LinkID: fakeLink, ClientID: clientID, FormID: formID,
		ExpiresAt: time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC), URL: fakeAddress}, nil
}
func (p *portalFake) PortalLinks(ctx context.Context, clientID string) ([]coreclient.PortalLinkStatus, error) {
	on := !p.linksOff
	return []coreclient.PortalLinkStatus{
		{LinkID: fakeLink, ClientID: clientID, FormID: fakeForm, State: "open", PublicOn: &on, CreatedAt: time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC), ExpiresAt: time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)},
		{LinkID: "old", ClientID: clientID, FormID: fakeForm, State: "used", PublicOn: &on},
	}, nil
}
func (p *portalFake) RevokePortalLink(ctx context.Context, linkID string) error {
	p.log("revoke:" + linkID)
	return nil
}
func (p *portalFake) PortalSubmissions(ctx context.Context, clientID string) ([]coreclient.PortalSubmissionStatus, error) {
	return []coreclient.PortalSubmissionStatus{{ID: fakeSub, ClientID: clientID, FormID: fakeForm, FormVersion: 1, SubmittedAt: time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)}}, nil
}
func (p *portalFake) PortalSubmission(ctx context.Context, id string) (coreclient.PortalSubmission, error) {
	if p.role == "front_desk" {
		return coreclient.PortalSubmission{}, &coreclient.APIError{Status: 403, Code: "forbidden"}
	}
	return coreclient.PortalSubmission{PortalSubmissionStatus: coreclient.PortalSubmissionStatus{ID: id, ClientID: fakeClient, FormID: fakeForm, FormVersion: 1},
		Answers: map[string]string{"reason": "SYNTH <b>answer</b>", "extra": "SYNTH extra"}}, nil
}
func (p *portalFake) PortalBookingRequests(ctx context.Context, status string) ([]coreclient.PortalBookingRequest, error) {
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
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "portal is off") || strings.Contains(rec.Body.String(), "Make link") {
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

func TestPortalFrontDesk(t *testing.T) {
	h, p := signedInPortal(t, "front_desk")
	rec := send(h, http.MethodGet, "/portal?client="+fakeClient, nil)
	body := rec.Body.String()
	for _, want := range []string{"SYNTH Sample intake (version 1)", "Make link", "Close link", "pill active\">open", "pill confirmed\">used",
		"Forms sent back", "pill confirmed\">received", "Appointment requests", "SYNTH Requester", "SYNTH-requester@example.invalid", "SYNTH Session"} {
		if !strings.Contains(body, want) {
			t.Errorf("front desk page lacks %q", want)
		}
	}
	if strings.Contains(body, "Read answers") {
		t.Fatal("front desk offered the answers")
	}
	if csp := rec.Header().Get("Content-Security-Policy"); strings.Contains(csp, "unsafe") || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("headers")
	}
	if strings.Contains(body, " onclick=") || strings.Contains(body, " onsubmit=") || strings.Contains(body, "<script>") {
		t.Fatal("inline script on the page")
	}

	// Make a link: post, redirect, get. The address is shown on one GET only.
	loc := makeLink(t, h)
	rec = send(h, http.MethodGet, loc, nil)
	body = rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, fakeAddress) || !strings.Contains(body, `data-copy="portal-link"`) ||
		!strings.Contains(body, "30 Nov 2026 18:00") || !strings.Contains(body, `<script src="/portal/copy.js" defer></script>`) {
		t.Fatalf("made link page = %d", rec.Code)
	}
	if body := send(h, http.MethodGet, "/portal?client="+fakeClient, nil).Body.String(); strings.Contains(body, "SYNTH-token") {
		t.Fatal("the link is shown again")
	}
	if rec := send(h, http.MethodPost, "/portal/links", url.Values{"client_id": {fakeClient}, "form_id": {fakeForm}, "days": {"31"}}); !strings.Contains(rec.Body.String(), "1 to 30") {
		t.Fatal("bad days accepted")
	}
	// Close a link.
	rec = send(h, http.MethodPost, "/portal/links/"+fakeLink+"/revoke", url.Values{"client_id": {fakeClient}})
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || !strings.Contains(loc, "notice=revoked") || !strings.Contains(loc, "client="+fakeClient) {
		t.Fatalf("revoke went to %q", loc)
	}
	if body := send(h, http.MethodGet, "/portal?client="+fakeClient+"&notice=revoked", nil).Body.String(); !strings.Contains(body, "will not open again") {
		t.Fatal("revoke notice")
	}
	calls := strings.Join(p.calls, ",")
	for _, want := range []string{"link:" + fakeClient + ":" + fakeForm, "revoke:" + fakeLink} {
		if !strings.Contains(calls, want) {
			t.Errorf("calls %s lack %s", calls, want)
		}
	}
}

// makeLink posts the make-link form and returns where it was sent: a 303 to
// the client's GET page whose address holds a one-time id, never the link.
func makeLink(t *testing.T, h *liveHandler) string {
	t.Helper()
	rec := send(h, http.MethodPost, "/portal/links", url.Values{"client_id": {fakeClient}, "form_id": {fakeForm}})
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/portal?client="+fakeClient+"&made=") {
		t.Fatalf("make link = %d to %q", rec.Code, loc)
	}
	if strings.Contains(loc, "SYNTH-token") || strings.Contains(loc, "SYNTH-ref") || strings.Contains(rec.Body.String(), "SYNTH-token") {
		t.Fatal("the link went into the address or the redirect")
	}
	for _, c := range rec.Result().Cookies() {
		if strings.Contains(c.Value, "SYNTH") {
			t.Fatal("the link went into a cookie")
		}
	}
	return loc
}

func TestPortalMadeLinkShownOnce(t *testing.T) {
	h, p := signedInPortal(t, "front_desk")
	loc := makeLink(t, h)
	if body := send(h, http.MethodGet, loc, nil).Body.String(); !strings.Contains(body, fakeAddress) || strings.Contains(body, "shown once and cannot") {
		t.Fatal("first GET does not show the link")
	}
	// A refresh: the client's links and a quiet note, no address, no new link.
	body := send(h, http.MethodGet, loc, nil).Body.String()
	if strings.Contains(body, "SYNTH-token") || !strings.Contains(body, "shown once and cannot be shown again") || !strings.Contains(body, "Close link") {
		t.Fatal("refresh shows the link or drops the client's links")
	}
	if n := strings.Count(strings.Join(p.calls, ","), "link:"); n != 1 {
		t.Fatalf("%d links made", n)
	}

	// An unknown or malformed id shows nothing.
	for _, id := range []string{"00112233445566778899aabbccddeeff", "SYNTH<script>", "zz"} {
		body := send(h, http.MethodGet, "/portal?client="+fakeClient+"&made="+url.QueryEscape(id), nil).Body.String()
		if strings.Contains(body, "SYNTH-token") || strings.Contains(body, "SYNTH<script>") || strings.Contains(body, "SYNTH&lt;script") {
			t.Fatalf("id %q showed something", id)
		}
	}

	// Never shown within two minutes: gone.
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	h.clock = func() time.Time { return now }
	loc = makeLink(t, h)
	now = now.Add(madeLinkTTL)
	if body := send(h, http.MethodGet, loc, nil).Body.String(); strings.Contains(body, "SYNTH-token") {
		t.Fatal("an expired link was shown")
	}

	// Another client's page, or another window, does not get it.
	loc = makeLink(t, h)
	other := strings.Replace(loc, "client="+fakeClient, "client=SYNTH-other", 1)
	if body := send(h, http.MethodGet, other, nil).Body.String(); strings.Contains(body, "SYNTH-token") {
		t.Fatal("shown on another client's page")
	}
	loc = makeLink(t, h)
	h2, _ := signedInPortal(t, "front_desk")
	if body := send(h2, http.MethodGet, loc, nil).Body.String(); strings.Contains(body, "SYNTH-token") {
		t.Fatal("shown in another window")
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

func TestPortalClinicianAnswers(t *testing.T) {
	h, _ := signedInPortal(t, "clinician")
	body := send(h, http.MethodGet, "/portal?client="+fakeClient, nil).Body.String()
	if strings.Contains(body, "Make link") || strings.Contains(body, "Appointment requests") || !strings.Contains(body, "Read answers") {
		t.Fatal("clinician controls are wrong")
	}
	rec := send(h, http.MethodGet, "/portal/submissions/"+fakeSub, nil)
	body = rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "SYNTH What brings you in?") || !strings.Contains(body, "SYNTH &lt;b&gt;answer&lt;/b&gt;") ||
		!strings.Contains(body, "SYNTH Seen a therapist before?") || !strings.Contains(body, "no answer") || !strings.Contains(body, "SYNTH extra") {
		t.Fatalf("answers page = %d", rec.Code)
	}
	if strings.Index(body, "What brings") > strings.Index(body, "Seen a therapist") {
		t.Fatal("answers not in the form's order")
	}
	if strings.Contains(body, "<form") && strings.Contains(body, `name="reason"`) {
		t.Fatal("answers are editable")
	}
	// Front desk is refused by the server.
	hd, _ := signedInPortal(t, "front_desk")
	if body := send(hd, http.MethodGet, "/portal/submissions/"+fakeSub, nil).Body.String(); !strings.Contains(body, "Your role may not do that") {
		t.Fatal("front desk read answers")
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

// TestPortalLinksOff: a server running the portal's staff side with its
// public pages off answers a new link with portal_off; the page says why
// and shows no link.
func TestPortalLinksOff(t *testing.T) {
	h, p := signedInPortal(t, "front_desk")
	p.linksOff = true
	rec := send(h, http.MethodPost, "/portal/links", url.Values{"client_id": {fakeClient}, "form_id": {fakeForm}})
	body := rec.Body.String()
	if !strings.Contains(body, "public pages are off") || strings.Contains(body, fakeAddress) {
		t.Fatalf("links-off page = %d", rec.Code)
	}
	if !strings.Contains(body, "SYNTH Sample intake (version 1)") {
		t.Fatal("the rest of the page is not shown")
	}
}

// TestPortalOpenLinkNote: while the server says its portal's public pages
// are off, an open link in a client's list carries a quiet note that it
// cannot be reached; a used link does not, and neither does any link once
// the pages run or when the server does not say.
func TestPortalOpenLinkNote(t *testing.T) {
	const note = "Not reachable until the portal's public pages are turned on on this server."
	h, p := signedInPortal(t, "front_desk")
	p.linksOff = true
	body := send(h, http.MethodGet, "/portal?client="+fakeClient, nil).Body.String()
	if strings.Count(body, note) != 1 {
		t.Fatalf("notes while off = %d", strings.Count(body, note))
	}
	p.linksOff = false
	if body := send(h, http.MethodGet, "/portal?client="+fakeClient, nil).Body.String(); strings.Contains(body, note) {
		t.Fatal("note shown while the public pages run")
	}
	off := false
	if linkUnreachable(coreclient.PortalLinkStatus{State: "open"}) || linkUnreachable(coreclient.PortalLinkStatus{State: "used", PublicOn: &off}) ||
		!linkUnreachable(coreclient.PortalLinkStatus{State: "open", PublicOn: &off}) {
		t.Fatal("linkUnreachable")
	}
}
