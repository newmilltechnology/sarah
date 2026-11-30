//go:build !assembly || m_videovisits

package main

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"newmill-platform/client/coreclient"
)

// The clinician's side of a video visit. The window opens the visit on the
// server, shows the client's link once, and runs the call in its own page.
// Video and audio go straight between the two computers; the server only
// passes the connection setup. The page cannot read the server's event
// stream itself (the window serves its pages, the server is elsewhere), so
// the window reads the stream for it and the page asks for what arrived,
// about once a second. Nothing about a visit is stored on disk or logged.

//go:embed ui/visit.js
var visitJS []byte

//go:embed ui/visit.css
var visitCSS []byte

// visitAPI is what the visit page asks of the server. *coreclient.Client
// implements it; tests use a fake.
type visitAPI interface {
	OpenVisit(ctx context.Context, appointmentID string) (coreclient.Visit, error)
	GetVisit(ctx context.Context, id string) (coreclient.Visit, error)
	FindVisit(ctx context.Context, appointmentID string) (coreclient.Visit, error)
	AdmitVisit(ctx context.Context, id string) (coreclient.Visit, error)
	EndVisit(ctx context.Context, id string) (coreclient.Visit, error)
	VisitSignal(ctx context.Context, id string, msg json.RawMessage) error
	VisitEvents(ctx context.Context, id string) (io.ReadCloser, error)
}

var _ visitAPI = (*coreclient.Client)(nil)

// Tunables, variables so tests can shorten them.
var (
	visitPageGone   = 30 * time.Second // no poll for this long: the page is gone, stop reading
	visitRetryWait  = time.Second      // wait before reading the stream again after it drops
	visitKeepServer = time.Minute      // during a call, keep the server sign-in alive this often
)

// visitCallCap is how long a call holds the lock off with no typing or
// clicking (Nicky, 2026-11-20: lock after 2 hours). After it the window's
// usual idle lock runs, so the window locks, and the call ends, 2 hours
// after the last input.
const visitCallCap = 2*time.Hour - lockIdle

const (
	visitQueueMax  = 256      // events waiting for the page; more means the page is stuck
	visitSignalMax = 32 << 10 // a signal from the page: an offer, a candidate or a bye
	visitRetries   = 5        // stream drops in a row before giving up
)

// Messages the visit page shows instead of the server's words.
const (
	visitOff      = "Video visits are off on this server."
	visitNotYet   = "This video visit cannot open yet: visits open shortly before the appointment starts."
	visitNotYours = "Only the appointment's own clinician can hold its video visit."
)

// visitEvent is one thing the page has not seen yet: a status change or a
// signal from the client, as the server sent it.
type visitEvent struct {
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

// visitRelay reads one visit's event stream for the page.
type visitRelay struct {
	id     string
	cancel context.CancelFunc
	gone   time.Duration // the tunables, fixed when the relay starts
	retry  time.Duration
	keep   time.Duration

	mu       sync.Mutex
	queue    []visitEvent
	status   string
	lastPoll time.Time
	lastKeep time.Time
	broken   bool // the stream is gone for good, or the page fell behind
	done     bool
}

// visitRelays are the window's open visits.
type visitRelays struct {
	mu   sync.Mutex
	byID map[string]*visitRelay

	// For the call cap: the last input seen, and the window's activity
	// time as a call poll last set it.
	lastInput time.Time
	callTouch time.Time
}

var relayRegistry sync.Map // *liveHandler -> *visitRelays

func (h *liveHandler) visits() *visitRelays {
	v, _ := relayRegistry.LoadOrStore(h, &visitRelays{byID: map[string]*visitRelay{}})
	return v.(*visitRelays)
}

func (h *liveHandler) visitAPI() (visitAPI, bool) {
	v, ok := h.api.(visitAPI)
	return v, ok
}

// visitPollPath reports whether a request is one the visit page sends by
// itself: its poll, and the signals (offer, ICE candidates) the browser
// raises on its own whenever the network changes. Neither is someone
// working, so neither counts as input; the poll holds the lock off only
// during a call (callTouch). Real clicks and keys still reach the window
// through session.js.
func visitPollPath(path string) bool {
	return strings.HasPrefix(path, "/visit/") && (strings.HasSuffix(path, "/poll") || strings.HasSuffix(path, "/signal"))
}

// visitID accepts a visit id as the server writes it: a lower-case uuid.
func visitID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case (c < '0' || c > '9') && (c < 'a' || c > 'f'):
			return false
		}
	}
	return true
}

func finalVisit(status string) bool {
	return status == "ended" || status == "expired" || status == "cancelled"
}

// visitRoutes serves everything under /visit.
func (h *liveHandler) visitRoutes(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch path {
	case "/visit/visit.js":
		serveBytes(w, r, "text/javascript; charset=utf-8", visitJS)
		return
	case "/visit/style.css":
		serveBytes(w, r, "text/css; charset=utf-8", visitCSS)
		return
	}
	api, ok := h.visitAPI()
	if !ok {
		h.visitMessage(w, r, visitOff)
		return
	}
	if path == "/visit/open" && r.Method == http.MethodPost {
		h.visitOpen(w, r, api)
		return
	}
	rest := strings.TrimPrefix(path, "/visit/")
	id, action, _ := strings.Cut(rest, "/")
	if !visitID(id) {
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	switch {
	case action == "" && r.Method != http.MethodPost:
		h.visitPage(w, r, api, id)
	case action == "poll" && r.Method != http.MethodPost:
		h.visitPoll(w, r, id)
	case action == "admit" && r.Method == http.MethodPost:
		h.visitChange(w, r, id, api.AdmitVisit)
	case action == "end" && r.Method == http.MethodPost:
		h.visitChange(w, r, id, api.EndVisit)
	case action == "signal" && r.Method == http.MethodPost:
		h.visitSignal(w, r, api, id)
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

func (h *liveHandler) visitMessage(w http.ResponseWriter, r *http.Request, msg string) {
	_, me := h.state()
	h.render(w, r, "message", pageView{Title: "Video visit", Me: me, Nav: "schedule", Error: msg})
}

// visitFailed shows a server refusal in the page's words.
func (h *liveHandler) visitFailed(w http.ResponseWriter, r *http.Request, err error) {
	var api *coreclient.APIError
	if errors.As(err, &api) {
		switch api.Status {
		case http.StatusNotFound:
			h.visitMessage(w, r, visitOff)
			return
		case http.StatusForbidden:
			h.visitMessage(w, r, visitNotYours)
			return
		}
	}
	h.fail(w, r, err)
}

type visitView struct {
	ID     string
	Status string
	Link   string // the client's link, only on the page that opened the visit
	ICE    string // the relay servers, as JSON for the page's script
}

// visitOpen goes back to the appointment's open visit, from this window or
// another, or opens one.
func (h *liveHandler) visitOpen(w http.ResponseWriter, r *http.Request, api visitAPI) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	appt := r.PostForm.Get("appointment_id")
	if appt == "" {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	if v, err := api.FindVisit(r.Context(), appt); err == nil && visitID(v.ID) && !finalVisit(v.Status) {
		redirect(w, "/visit/"+v.ID)
		return
	}
	v, err := api.OpenVisit(r.Context(), appt)
	if err != nil {
		var ae *coreclient.APIError
		if errors.As(err, &ae) && ae.Status == http.StatusConflict {
			// No open visit was found above, so the server is saying it
			// is too early.
			h.visitMessage(w, r, visitNotYet)
			return
		}
		h.visitFailed(w, r, err)
		return
	}
	if !visitID(v.ID) {
		h.fail(w, r, errors.New("visit id"))
		return
	}
	h.startRelay(api, v.ID)
	_, me := h.state()
	h.render(w, r, "visit", pageView{Title: "Video visit", Me: me, Nav: "schedule",
		Data: visitView{ID: v.ID, Status: v.Status, Link: v.GuestLink, ICE: iceJSON(v.ICEServers)}})
}

// visitPage shows a visit this clinician holds, without the client's link.
func (h *liveHandler) visitPage(w http.ResponseWriter, r *http.Request, api visitAPI, id string) {
	v, err := api.GetVisit(r.Context(), id)
	if err != nil {
		h.visitFailed(w, r, err)
		return
	}
	if !finalVisit(v.Status) {
		h.startRelay(api, id)
	}
	_, me := h.state()
	h.render(w, r, "visit", pageView{Title: "Video visit", Me: me, Nav: "schedule",
		Data: visitView{ID: id, Status: v.Status, ICE: iceJSON(v.ICEServers)}})
}

func iceJSON(servers []json.RawMessage) string {
	if servers == nil {
		servers = []json.RawMessage{}
	}
	b, err := json.Marshal(servers)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// startRelay starts reading the visit's stream, unless it is being read.
func (h *liveHandler) startRelay(api visitAPI, id string) {
	rs := h.visits()
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if old, ok := rs.byID[id]; ok {
		old.mu.Lock()
		running := !old.done
		old.mu.Unlock()
		if running {
			return
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	rl := &visitRelay{id: id, cancel: cancel, lastPoll: time.Now(), gone: visitPageGone, retry: visitRetryWait, keep: visitKeepServer}
	rs.byID[id] = rl
	go rl.run(ctx, api)
}

func (h *liveHandler) relay(id string) *visitRelay {
	rs := h.visits()
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.byID[id]
}

// stopRelay stops reading a visit's stream.
func (h *liveHandler) stopRelay(id string) {
	if rl := h.relay(id); rl != nil {
		rl.cancel()
	}
}

// run reads the stream until the visit ends, the page goes away, or the
// stream cannot be read.
func (rl *visitRelay) run(ctx context.Context, api visitAPI) {
	defer func() {
		rl.mu.Lock()
		rl.done = true
		rl.mu.Unlock()
		rl.cancel()
	}()
	go rl.watch(ctx)
	fails := 0
	for ctx.Err() == nil {
		body, err := api.VisitEvents(ctx, rl.id)
		if err != nil {
			var ae *coreclient.APIError
			if errors.As(err, &ae) || errors.Is(err, coreclient.ErrNotSignedIn) {
				rl.fail()
				return
			}
		} else {
			fails = 0
			rl.read(ctx, body)
			_ = body.Close()
		}
		if rl.final() || ctx.Err() != nil {
			return
		}
		fails++
		if fails >= visitRetries {
			rl.fail()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(rl.retry):
		}
	}
}

// watch stops the relay when the page has not asked for a while.
func (rl *visitRelay) watch(ctx context.Context) {
	t := time.NewTicker(rl.gone / 4)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			rl.mu.Lock()
			gone := time.Since(rl.lastPoll) >= rl.gone
			rl.mu.Unlock()
			if gone {
				rl.cancel()
				return
			}
		}
	}
}

// read turns server-sent events into the queue. Only "status" and
// "signal" events with JSON data are kept; comments are keep-alives.
func (rl *visitRelay) read(ctx context.Context, body io.Reader) {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 4096), 128<<10)
	event, data := "", ""
	for sc.Scan() {
		if ctx.Err() != nil {
			return
		}
		line := sc.Text()
		switch {
		case line == "":
			if (event == "status" || event == "signal") && json.Valid([]byte(data)) {
				rl.push(visitEvent{Event: event, Data: json.RawMessage(data)})
			}
			event, data = "", ""
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
		}
	}
}

func (rl *visitRelay) push(e visitEvent) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if e.Event == "status" {
		var s struct {
			Status string `json:"status"`
		}
		if json.Unmarshal(e.Data, &s) == nil {
			rl.status = s.Status
		}
	}
	if len(rl.queue) >= visitQueueMax {
		rl.broken = true
		return
	}
	rl.queue = append(rl.queue, e)
}

func (rl *visitRelay) fail() {
	rl.mu.Lock()
	rl.broken = true
	rl.mu.Unlock()
}

func (rl *visitRelay) final() bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	return finalVisit(rl.status)
}

type visitPollReply struct {
	Events []visitEvent `json:"events"`
	Status string       `json:"status"`
	Lost   bool         `json:"lost"` // the window can no longer follow the visit
}

// visitPoll hands the page what arrived since it last asked. During a call
// it counts as activity, so the window does not lock mid-call, and it
// keeps the server's sign-in alive the way the page's own activity does.
func (h *liveHandler) visitPoll(w http.ResponseWriter, r *http.Request, id string) {
	rl := h.relay(id)
	if rl == nil {
		writeJSONReply(w, http.StatusOK, visitPollReply{Events: []visitEvent{}, Lost: true})
		return
	}
	now := h.clock()
	rl.mu.Lock()
	rl.lastPoll = time.Now()
	out := visitPollReply{Events: rl.queue, Status: rl.status, Lost: rl.broken || (rl.done && !finalVisit(rl.status))}
	rl.queue = nil
	keep := rl.status == "in_progress" && now.Sub(rl.lastKeep) >= rl.keep
	if keep {
		rl.lastKeep = now
	}
	rl.mu.Unlock()
	if out.Events == nil {
		out.Events = []visitEvent{}
	}
	if keep {
		if _, err := h.api.Me(r.Context()); err != nil && h.signedOutOn(err) {
			out.Lost = true
		}
	}
	// Only a call the window can still follow holds the lock off: a broken
	// stream leaves the last status at in_progress, and that must not keep
	// an unattended window open.
	if out.Status == "in_progress" && !out.Lost {
		h.callTouch(now)
	}
	writeJSONReply(w, http.StatusOK, out)
}

// callTouch holds the lock off for a call, until visitCallCap after the
// last real input. Any activity time a call poll did not set is input.
func (h *liveHandler) callTouch(now time.Time) {
	rs := h.visits()
	h.mu.Lock()
	defer h.mu.Unlock()
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if !h.lastActive.Equal(rs.callTouch) {
		rs.lastInput = h.lastActive
	}
	if now.Sub(rs.lastInput) > visitCallCap {
		return
	}
	h.lastActive, rs.callTouch = now, now
}

// visitChange admits the client or ends the visit, and answers the page
// with the new status.
func (h *liveHandler) visitChange(w http.ResponseWriter, r *http.Request, id string, do func(context.Context, string) (coreclient.Visit, error)) {
	v, err := do(r.Context(), id)
	if err != nil {
		writeJSONReply(w, visitErrStatus(err), map[string]string{"error": "refused"})
		return
	}
	if finalVisit(v.Status) {
		h.stopRelay(id)
	}
	writeJSONReply(w, http.StatusOK, map[string]string{"status": v.Status})
}

func visitErrStatus(err error) int {
	var ae *coreclient.APIError
	if errors.As(err, &ae) && ae.Status >= 400 && ae.Status < 500 {
		return ae.Status
	}
	return http.StatusBadGateway
}

// visitSignal passes one message from the page to the client: an offer, an
// ICE candidate or a bye. The message is checked for its type only and
// passed on as it is; it is never logged.
func (h *liveHandler) visitSignal(w http.ResponseWriter, r *http.Request, api visitAPI, id string) {
	b, err := io.ReadAll(io.LimitReader(r.Body, visitSignalMax+1))
	if err != nil || len(b) > visitSignalMax {
		writeJSONReply(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "too large"})
		return
	}
	var m struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(b, &m) != nil || (m.Type != "offer" && m.Type != "ice" && m.Type != "bye") {
		writeJSONReply(w, http.StatusBadRequest, map[string]string{"error": "invalid"})
		return
	}
	if err := api.VisitSignal(r.Context(), id, json.RawMessage(b)); err != nil {
		writeJSONReply(w, visitErrStatus(err), map[string]string{"error": "refused"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
