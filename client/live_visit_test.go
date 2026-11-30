//go:build !assembly || m_videovisits

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"newmill-platform/client/coreclient"
)

const (
	fakeVisit     = "6c6c6c6c-0000-4000-8000-0000000000f7"
	fakeVisitLink = "https://127.0.0.1:8444/portal/visit/" + fakeClinic + ".SYNTH-secret"
)

// visitFake is the window's fake server with the video visit routes on. Its
// visit calls run on the relay's goroutine too, so they keep their own lock.
type visitFake struct {
	*fakeAPI
	mu        sync.Mutex
	status    string
	opened    int
	signals   []string
	streams   int
	stream    *io.PipeWriter
	eventsErr error
	ctxs      []context.Context
	openErr   error
	meCalls   int
}

func newVisitFake(role string) *visitFake {
	return &visitFake{fakeAPI: &fakeAPI{role: role}, status: "scheduled"}
}

func (v *visitFake) visit() coreclient.Visit {
	return coreclient.Visit{ID: fakeVisit, AppointmentID: "a1", Status: v.status, ICEServers: []json.RawMessage{json.RawMessage(`{"urls":["stun:127.0.0.1:3478"]}`)}}
}
func (v *visitFake) OpenVisit(ctx context.Context, appt string) (coreclient.Visit, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.openErr != nil {
		return coreclient.Visit{}, v.openErr
	}
	v.opened++
	out := v.visit()
	out.GuestLink = fakeVisitLink
	return out, nil
}
func (v *visitFake) GetVisit(ctx context.Context, id string) (coreclient.Visit, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if id != fakeVisit {
		return coreclient.Visit{}, &coreclient.APIError{Status: 404, Code: "not_found"}
	}
	return v.visit(), nil
}
func (v *visitFake) FindVisit(ctx context.Context, appt string) (coreclient.Visit, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if appt != "a1" || v.opened == 0 || finalVisit(v.status) {
		return coreclient.Visit{}, &coreclient.APIError{Status: 404, Code: "not_found"}
	}
	return v.visit(), nil
}
func (v *visitFake) AdmitVisit(ctx context.Context, id string) (coreclient.Visit, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.status != "waiting" {
		return coreclient.Visit{}, &coreclient.APIError{Status: 409, Code: "conflict"}
	}
	v.status = "in_progress"
	return v.visit(), nil
}
func (v *visitFake) EndVisit(ctx context.Context, id string) (coreclient.Visit, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.status = "ended"
	return v.visit(), nil
}
func (v *visitFake) VisitSignal(ctx context.Context, id string, msg json.RawMessage) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.signals = append(v.signals, string(msg))
	return nil
}
func (v *visitFake) VisitEvents(ctx context.Context, id string) (io.ReadCloser, error) {
	pr, pw := io.Pipe()
	v.mu.Lock()
	if v.eventsErr != nil {
		defer v.mu.Unlock()
		return nil, v.eventsErr
	}
	v.streams++
	v.stream = pw
	v.ctxs = append(v.ctxs, ctx)
	v.mu.Unlock()
	go func() { <-ctx.Done(); _ = pw.CloseWithError(ctx.Err()) }()
	return pr, nil
}
func (v *visitFake) Me(ctx context.Context) (coreclient.Me, error) {
	v.mu.Lock()
	v.meCalls++
	v.mu.Unlock()
	return v.fakeAPI.Me(ctx)
}

// say writes server-sent events into the open stream.
func (v *visitFake) say(t *testing.T, raw string) {
	t.Helper()
	var pw *io.PipeWriter
	eventually(t, func() bool {
		v.mu.Lock()
		defer v.mu.Unlock()
		pw = v.stream
		return pw != nil
	})
	if _, err := io.WriteString(pw, raw); err != nil {
		t.Fatal(err)
	}
}

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out")
}

func signedInVisit(t *testing.T, role string) (*liveHandler, *visitFake, *time.Time) {
	t.Helper()
	v := newVisitFake(role)
	h := newLiveHandler(v, time.UTC)
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	h.clock = func() time.Time { return now }
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	if rec := send(h, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}}); rec.Header().Get("Location") != "/" {
		t.Fatalf("sign-in went to %q", rec.Header().Get("Location"))
	}
	t.Cleanup(func() { h.stopRelay(fakeVisit) })
	return h, v, &now
}

func poll(t *testing.T, h http.Handler) visitPollReply {
	t.Helper()
	rec := send(h, http.MethodGet, "/visit/"+fakeVisit+"/poll", nil)
	if rec.Code != 200 {
		t.Fatalf("poll = %d %s", rec.Code, rec.Body.String())
	}
	var out visitPollReply
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestScheduleOffersVideoVisitToItsClinicianOnly(t *testing.T) {
	h, _, _ := signedInVisit(t, "clinician")
	if body := send(h, http.MethodGet, "/schedule?day=2026-11-23", nil).Body.String(); !strings.Contains(body, `action="/visit/open"`) || !strings.Contains(body, `name="appointment_id" value="a1"`) {
		t.Fatalf("the clinician's own booked appointment has no video visit button: %s", body)
	}
	a, _, _ := signedInVisit(t, "admin")
	if strings.Contains(send(a, http.MethodGet, "/schedule?day=2026-11-23", nil).Body.String(), "/visit/open") {
		t.Fatal("someone else's appointment offered a video visit")
	}
}

func TestVisitOffWithoutTheRoutes(t *testing.T) {
	h, _ := signedIn(t, "clinician")
	rec := send(h, http.MethodPost, "/visit/open", url.Values{"appointment_id": {"a1"}})
	if !strings.Contains(rec.Body.String(), visitOff) {
		t.Fatalf("no visit API: %s", rec.Body.String())
	}
	v := newVisitFake("clinician")
	v.openErr = &coreclient.APIError{Status: 404, Code: "not_found"}
	h2 := newLiveHandler(v, time.UTC)
	h2.clock = h.clock
	send(h2, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	send(h2, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}})
	if rec := send(h2, http.MethodPost, "/visit/open", url.Values{"appointment_id": {"a1"}}); !strings.Contains(rec.Body.String(), visitOff) {
		t.Fatalf("server 404: %s", rec.Body.String())
	}
	v.openErr = &coreclient.APIError{Status: 409, Code: "conflict"}
	if rec := send(h2, http.MethodPost, "/visit/open", url.Values{"appointment_id": {"a1"}}); !strings.Contains(rec.Body.String(), visitNotYet) {
		t.Fatalf("server 409: %s", rec.Body.String())
	}
}

func TestOpenShowsTheLinkOnceAndComesBack(t *testing.T) {
	h, v, _ := signedInVisit(t, "clinician")
	rec := send(h, http.MethodPost, "/visit/open", url.Values{"appointment_id": {"a1"}})
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, fakeVisitLink) || !strings.Contains(body, `data-id="`+fakeVisit+`"`) || !strings.Contains(body, `src="/visit/visit.js"`) {
		t.Fatalf("open = %d %s", rec.Code, body)
	}
	if !strings.Contains(body, `stun:127.0.0.1:3478`) {
		t.Fatal("the relay servers did not reach the page")
	}
	// Again for the same appointment, as after a restart: the server finds
	// the same visit, no new one is opened, and the link is not shown.
	rec = send(h, http.MethodPost, "/visit/open", url.Values{"appointment_id": {"a1"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/visit/"+fakeVisit {
		t.Fatalf("second open = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	page := send(h, http.MethodGet, "/visit/"+fakeVisit, nil).Body.String()
	if strings.Contains(page, "SYNTH-secret") || !strings.Contains(page, `data-status="scheduled"`) {
		t.Fatalf("the visit page showed the link again or lost the status: %s", page)
	}
	v.mu.Lock()
	opened := v.opened
	v.mu.Unlock()
	if opened != 1 {
		t.Fatalf("opened %d visits", opened)
	}
	if send(h, http.MethodGet, "/visit/not-a-visit", nil).Code != 404 || send(h, http.MethodGet, "/visit/"+strings.ToUpper(fakeVisit), nil).Code != 404 {
		t.Fatal("a malformed visit id was accepted")
	}
}

func TestRelayHandsOverEventsInOrder(t *testing.T) {
	h, v, _ := signedInVisit(t, "clinician")
	send(h, http.MethodPost, "/visit/open", url.Values{"appointment_id": {"a1"}})
	v.say(t, "event: status\ndata: {\"status\":\"waiting\"}\n\n: keep-alive\n\nevent: signal\ndata: {\"type\":\"ready\"}\n\nevent: other\ndata: {}\n\nevent: signal\ndata: not json\n\n")
	var got []visitEvent
	eventually(t, func() bool {
		got = append(got, poll(t, h).Events...)
		return len(got) >= 2
	})
	if len(got) != 2 || got[0].Event != "status" || string(got[0].Data) != `{"status":"waiting"}` || got[1].Event != "signal" || string(got[1].Data) != `{"type":"ready"}` {
		t.Fatalf("events = %+v", got)
	}
	if p := poll(t, h); len(p.Events) != 0 || p.Status != "waiting" || p.Lost {
		t.Fatalf("second poll = %+v", p)
	}
}

func TestSignalsPassOnAsTheyAre(t *testing.T) {
	h, v, _ := signedInVisit(t, "clinician")
	offer := `{"type":"offer","data":{"type":"offer","sdp":"v=0 SYNTH"}}`
	if rec := sendJSON(h, "/visit/"+fakeVisit+"/signal", offer); rec.Code != http.StatusNoContent {
		t.Fatalf("offer = %d %s", rec.Code, rec.Body.String())
	}
	for _, bad := range []string{`{"type":"answer"}`, `{"type":"ready"}`, `not json`} {
		if rec := sendJSON(h, "/visit/"+fakeVisit+"/signal", bad); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d", bad, rec.Code)
		}
	}
	big := `{"type":"ice","data":"` + strings.Repeat("a", visitSignalMax) + `"}`
	if rec := sendJSON(h, "/visit/"+fakeVisit+"/signal", big); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized = %d", rec.Code)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.signals) != 1 || v.signals[0] != offer {
		t.Fatalf("signals = %q", v.signals)
	}
}

func TestAdmitAndEnd(t *testing.T) {
	h, v, _ := signedInVisit(t, "clinician")
	send(h, http.MethodPost, "/visit/open", url.Values{"appointment_id": {"a1"}})
	eventually(t, func() bool {
		v.mu.Lock()
		defer v.mu.Unlock()
		return v.streams == 1
	})
	if rec := sendJSON(h, "/visit/"+fakeVisit+"/admit", `{}`); rec.Code != http.StatusConflict {
		t.Fatalf("admit before the client waits = %d", rec.Code)
	}
	v.mu.Lock()
	v.status = "waiting"
	v.mu.Unlock()
	if rec := sendJSON(h, "/visit/"+fakeVisit+"/admit", `{}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"in_progress"`) {
		t.Fatalf("admit = %d %s", rec.Code, rec.Body.String())
	}
	if rec := sendJSON(h, "/visit/"+fakeVisit+"/end", `{}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ended"`) {
		t.Fatalf("end = %d %s", rec.Code, rec.Body.String())
	}
	eventually(t, func() bool {
		v.mu.Lock()
		defer v.mu.Unlock()
		return len(v.ctxs) == 1 && v.ctxs[0].Err() != nil
	})
	// The visit is over, so opening the appointment again asks the server.
	send(h, http.MethodPost, "/visit/open", url.Values{"appointment_id": {"a1"}})
	v.mu.Lock()
	opened := v.opened
	v.mu.Unlock()
	if opened != 2 {
		t.Fatalf("opened = %d", opened)
	}
}

func TestPollKeepsTheWindowOpenOnlyDuringACall(t *testing.T) {
	h, v, now := signedInVisit(t, "clinician")
	send(h, http.MethodPost, "/visit/open", url.Values{"appointment_id": {"a1"}})
	v.say(t, "event: status\ndata: {\"status\":\"waiting\"}\n\n")
	eventually(t, func() bool { return poll(t, h).Status == "waiting" })
	// Waiting: polls are not someone working, so the window still locks.
	*now = now.Add(10 * time.Minute)
	poll(t, h)
	*now = now.Add(5 * time.Minute)
	if loc := send(h, http.MethodGet, "/schedule", nil).Header().Get("Location"); loc != "/signin?locked=1" {
		t.Fatalf("a waiting visit kept the window open: %q", loc)
	}

	h, v, now = signedInVisit(t, "clinician")
	send(h, http.MethodPost, "/visit/open", url.Values{"appointment_id": {"a1"}})
	v.say(t, "event: status\ndata: {\"status\":\"in_progress\"}\n\n")
	eventually(t, func() bool { return poll(t, h).Status == "in_progress" })
	v.mu.Lock()
	before := v.meCalls
	v.mu.Unlock()
	for i := 0; i < 3; i++ {
		*now = now.Add(10 * time.Minute)
		poll(t, h)
	}
	if loc := send(h, http.MethodGet, "/schedule", nil).Header().Get("Location"); loc != "" {
		t.Fatalf("a call in progress let the window lock: %q", loc)
	}
	v.mu.Lock()
	after := v.meCalls
	v.mu.Unlock()
	if after == before {
		t.Fatal("a call in progress did not keep the server sign-in alive")
	}
}

func TestRelayStopsWhenThePageIsGone(t *testing.T) {
	old := visitPageGone
	visitPageGone = 80 * time.Millisecond
	defer func() { visitPageGone = old }()
	h, v, _ := signedInVisit(t, "clinician")
	send(h, http.MethodPost, "/visit/open", url.Values{"appointment_id": {"a1"}})
	eventually(t, func() bool {
		v.mu.Lock()
		defer v.mu.Unlock()
		return len(v.ctxs) == 1 && v.ctxs[0].Err() != nil
	})
	if p := poll(t, h); !p.Lost {
		t.Fatalf("a stopped relay did not say so: %+v", p)
	}
}

func TestRelayReadsAgainAfterADrop(t *testing.T) {
	old := visitRetryWait
	visitRetryWait = 10 * time.Millisecond
	defer func() { visitRetryWait = old }()
	h, v, _ := signedInVisit(t, "clinician")
	send(h, http.MethodPost, "/visit/open", url.Values{"appointment_id": {"a1"}})
	v.say(t, "event: status\ndata: {\"status\":\"waiting\"}\n\n")
	v.mu.Lock()
	first := v.stream
	v.mu.Unlock()
	_ = first.Close()
	eventually(t, func() bool {
		v.mu.Lock()
		defer v.mu.Unlock()
		return v.streams == 2
	})
	if p := poll(t, h); p.Lost {
		t.Fatalf("one drop lost the visit: %+v", p)
	}
}

// A stream that breaks during a call leaves the last status at in_progress;
// that must not hold the lock off.
func TestBrokenCallStillLocks(t *testing.T) {
	h, v, now := signedInVisit(t, "clinician")
	send(h, http.MethodPost, "/visit/open", url.Values{"appointment_id": {"a1"}})
	v.say(t, "event: status\ndata: {\"status\":\"in_progress\"}\n\n")
	eventually(t, func() bool { return poll(t, h).Status == "in_progress" })
	v.mu.Lock()
	v.eventsErr = &coreclient.APIError{Status: 401, Code: "unauthenticated"}
	first := v.stream
	v.mu.Unlock()
	_ = first.Close()
	eventually(t, func() bool { return poll(t, h).Lost })
	*now = now.Add(10 * time.Minute)
	if p := poll(t, h); p.Status != "in_progress" || !p.Lost {
		t.Fatalf("poll = %+v", p)
	}
	*now = now.Add(4 * time.Minute)
	if loc := send(h, http.MethodGet, "/schedule", nil).Header().Get("Location"); loc != "/signin?locked=1" {
		t.Fatalf("a broken call kept the window open: %q", loc)
	}
}

// Nicky, 2026-11-20: a call with no typing or clicking locks after 2 hours;
// any input starts the 2 hours again.
func TestCallLocksAfterTwoHoursWithoutInput(t *testing.T) {
	h, v, now := signedInVisit(t, "clinician")
	start := *now
	send(h, http.MethodPost, "/visit/open", url.Values{"appointment_id": {"a1"}})
	v.say(t, "event: status\ndata: {\"status\":\"in_progress\"}\n\n")
	eventually(t, func() bool { return poll(t, h).Status == "in_progress" })
	for *now = start.Add(5 * time.Minute); now.Before(start.Add(time.Hour)); *now = now.Add(5 * time.Minute) {
		poll(t, h)
	}
	// Someone clicks at the one-hour mark.
	if rec := send(h, http.MethodPost, "/session/state", nil); strings.Contains(rec.Body.String(), "true") {
		t.Fatalf("locked at one hour: %s", rec.Body.String())
	}
	input := *now
	for *now = input.Add(time.Minute); now.Before(input.Add(2*time.Hour - time.Minute)); *now = now.Add(time.Minute) {
		poll(t, h)
	}
	// GET /session/state only reads; a page load would count as input.
	if body := send(h, http.MethodGet, "/session/state", nil).Body.String(); !strings.Contains(body, `"locked":false`) {
		t.Fatalf("locked before 2 hours without input: %s", body)
	}
	*now = input.Add(2 * time.Hour)
	if body := send(h, http.MethodGet, "/session/state", nil).Body.String(); !strings.Contains(body, `"locked":true`) {
		t.Fatalf("a call with no input for 2 hours did not lock: %s", body)
	}
}

// Requests the visit page sends by itself are not input: only real clicks
// and keys (through session.js) reset the two-hour cap.
func TestVisitBackgroundRequestsAreNotInput(t *testing.T) {
	for path, want := range map[string]bool{
		"/visit/" + fakeVisit + "/poll":   true,
		"/visit/" + fakeVisit + "/signal": true,
		"/visit/" + fakeVisit + "/admit":  false,
		"/visit/" + fakeVisit + "/end":    false,
		"/visit/open":                     false,
		"/schedule":                       false,
	} {
		if got := visitPollPath(path); got != want {
			t.Errorf("visitPollPath(%q) = %v, want %v", path, got, want)
		}
	}
}
