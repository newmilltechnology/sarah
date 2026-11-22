package visitweb

import (
	"bufio"
	"context"
	"encoding/json"
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/guard"
	"newmill-platform/internal/modules/videovisits"
	"newmill-platform/internal/modules/videovisits/visitsvc"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
)

// Synthetic ids only.
const (
	tenantA   = "11111111-1111-4111-8111-111111111111"
	host      = "33333333-3333-4333-8333-333333333333"
	clientRef = "66666666-6666-4666-8666-666666666666"
	apptID    = "7777aaaa-7777-4777-8777-77777777abcd"
)

var start = time.Date(2026, 11, 20, 18, 0, 0, 0, time.UTC)

type policies struct{}

func (policies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}, CareTeam: team{}}, nil
}

type team struct{}

func (team) OnCareTeam(tenantID, userID, ref string) bool {
	return ref == clientRef && userID == host
}

type appts struct{}

func (appts) Appointment(ctx context.Context, tenantID, id string) (visitsvc.Appointment, bool, error) {
	if tenantID != tenantA || id != apptID {
		return visitsvc.Appointment{}, false, nil
	}
	return visitsvc.Appointment{ID: apptID, TenantID: tenantA, HostID: host, GuestRef: clientRef,
		Start: start, End: start.Add(50 * time.Minute), Bookable: true, Synthetic: true}, true, nil
}

type shellCall struct {
	status  int
	title   string
	scripts []string
}

type rig struct {
	h      *Handler
	svc    *visitsvc.Service
	store  *visitsvc.MemoryStore
	hub    *Hub
	opened visitsvc.Opened
	mu     sync.Mutex
	shells []shellCall
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{store: visitsvc.NewMemoryStore(), hub: NewHub()}
	reg := settings.NewRegistry()
	if err := reg.Register(videovisits.Settings()...); err != nil {
		t.Fatal(err)
	}
	sets := settings.NewMemoryStore()
	if err := sets.Put(context.Background(), tenantA, videovisits.KeyEnabled, "true", host, start); err != nil {
		t.Fatal(err)
	}
	w := audit.NewWriter(audit.NewMemoryStore())
	g, err := guard.New(policies{}, w, "test")
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return start }
	r.svc, err = visitsvc.New(r.store, appts{}, g, w, &settings.Settings{Registry: reg, Store: sets}, videovisits.NewFakeProvider(), clock)
	if err != nil {
		t.Fatal(err)
	}
	shell := func(w http.ResponseWriter, status int, title string, main template.HTML, scripts []string) error {
		r.mu.Lock()
		r.shells = append(r.shells, shellCall{status, title, scripts})
		r.mu.Unlock()
		w.WriteHeader(status)
		_, err := w.Write([]byte(main))
		return err
	}
	r.h, err = New(r.svc, r.store, r.hub, shell, nil, clock)
	if err != nil {
		t.Fatal(err)
	}
	r.h.poll = 10 * time.Millisecond
	r.opened, err = r.svc.Open(context.Background(), hostActor(), apptID)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func hostActor() authz.Actor {
	return authz.Actor{TenantID: tenantA, UserID: host, Role: authz.RoleClinician, MFAVerified: true}
}

func (r *rig) do(method, path, body string, hdr map[string]string, cookie *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec
}

var jsonHdr = map[string]string{"Content-Type": "application/json"}

func link(secret string) string { return tenantA + "." + secret }

func (r *rig) join(t *testing.T) *http.Cookie {
	t.Helper()
	rec := r.do("POST", Prefix+"join", `{"link":"`+link(r.opened.GuestSecret)+`"}`, jsonHdr, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("join: %d", rec.Code)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == CookieName {
			return c
		}
	}
	t.Fatal("no cookie")
	return nil
}

func TestNewRefusesNil(t *testing.T) {
	if _, err := New(nil, nil, nil, nil, nil, nil); err == nil {
		t.Fatal("nil dependencies accepted")
	}
}

func TestPageAndScript(t *testing.T) {
	r := newRig(t)
	for _, p := range []string{Prefix + link(r.opened.GuestSecret), Prefix} {
		if rec := r.do("GET", p, "", nil, nil); rec.Code != http.StatusOK {
			t.Fatalf("page: %d", rec.Code)
		}
	}
	if len(r.shells) != 2 || r.shells[0].scripts[0] != ScriptPath {
		t.Fatalf("shell calls %+v", r.shells)
	}
	// Loading the page does not use up the link.
	if _, ok, _ := r.store.TokenByHash(context.Background(), tenantA, videovisits.HashToken(r.opened.GuestSecret)); !ok {
		t.Fatal("token missing")
	}
	for _, bad := range []string{Prefix + "nope", Prefix + tenantA + ".short", Prefix + link(r.opened.GuestSecret) + "x", Prefix + "AAAAAAAA-1111-4111-8111-111111111111." + r.opened.GuestSecret, Prefix + "a/b"} {
		if rec := r.do("GET", bad, "", nil, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%d for a bad path", rec.Code)
		}
	}
	rec := r.do("GET", ScriptPath, "", nil, nil)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/javascript") || !strings.Contains(rec.Body.String(), "RTCPeerConnection") {
		t.Fatal("script not served")
	}
	if rec := r.do("DELETE", Prefix, "", nil, nil); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("delete: %d", rec.Code)
	}
}

func TestJoin(t *testing.T) {
	r := newRig(t)
	body := `{"link":"` + link(r.opened.GuestSecret) + `"}`
	if rec := r.do("POST", Prefix+"join", body, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("no JSON type: %d", rec.Code)
	}
	if rec := r.do("POST", Prefix+"join", body, map[string]string{"Content-Type": "application/json", "Origin": "https://evil.example"}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("cross origin: %d", rec.Code)
	}
	if rec := r.do("POST", Prefix+"join", `{"link":"x"}`, jsonHdr, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad link: %d", rec.Code)
	}
	if rec := r.do("POST", Prefix+"join", `{"link":"`+link(r.opened.HostSecret)+`"}`, jsonHdr, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("host link on the guest page: %d", rec.Code)
	}
	rec := r.do("POST", Prefix+"join", body, map[string]string{"Content-Type": "application/json", "Origin": "http://example.com"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("join: %d", rec.Code)
	}
	var st state
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || st.Status != "waiting" || st.Role != videovisits.GuestRole || st.ICEServers == nil {
		t.Fatalf("state %+v %v", st, err)
	}
	c := rec.Result().Cookies()[0]
	if c.Name != CookieName || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != Prefix || len(c.Value) != 43 {
		t.Fatalf("cookie attributes wrong")
	}
	if strings.Contains(rec.Body.String(), r.opened.GuestSecret) {
		t.Fatal("response echoes the link")
	}
	if rec := r.do("POST", Prefix+"join", body, jsonHdr, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("second join: %d", rec.Code)
	}
	if rec := r.do("GET", Prefix+"me", "", nil, c); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"waiting"`) {
		t.Fatalf("me: %d", rec.Code)
	}
	if rec := r.do("GET", Prefix+"me", "", nil, &http.Cookie{Name: CookieName, Value: strings.Repeat("A", 43)}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("me with a made-up cookie: %d", rec.Code)
	}
}

func TestSignal(t *testing.T) {
	r := newRig(t)
	c := r.join(t)
	ans := `{"type":"answer","data":{"type":"answer","sdp":"synthetic"}}`
	if rec := r.do("POST", Prefix+"signal", ans, jsonHdr, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no session: %d", rec.Code)
	}
	if rec := r.do("POST", Prefix+"signal", ans, jsonHdr, c); rec.Code != http.StatusConflict {
		t.Fatalf("before admit: %d", rec.Code)
	}
	if _, err := r.svc.Admit(context.Background(), hostActor(), r.opened.Visit.ID); err != nil {
		t.Fatal(err)
	}
	if rec := r.do("POST", Prefix+"signal", ans, jsonHdr, c); rec.Code != http.StatusConflict {
		t.Fatalf("host not connected: %d", rec.Code)
	}
	msgs, leave := r.hub.Subscribe(tenantA, r.opened.Visit.ID, videovisits.HostRole)
	defer leave()
	if rec := r.do("POST", Prefix+"signal", ans, jsonHdr, c); rec.Code != http.StatusNoContent {
		t.Fatalf("signal: %d", rec.Code)
	}
	if m := <-msgs; m.Type != TypeAnswer || !strings.Contains(string(m.Data), "synthetic") {
		t.Fatalf("got %+v", m)
	}
	for name, body := range map[string]string{
		"offer from guest": `{"type":"offer","data":{}}`,
		"unknown type":     `{"type":"x"}`,
		"too big":          `{"type":"ice","data":"` + strings.Repeat("a", MaxSignalBytes+1) + `"}`,
		"not json":         `nope`,
	} {
		if rec := r.do("POST", Prefix+"signal", body, jsonHdr, c); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
}

type sse struct {
	event, data string
}

func readEvents(t *testing.T, sc *bufio.Scanner, out chan<- sse) {
	var ev sse
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			ev.event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			ev.data = strings.TrimPrefix(line, "data: ")
		case line == "" && ev.event != "":
			out <- ev
			ev = sse{}
		}
	}
	close(out)
}

func next(t *testing.T, ch <-chan sse) sse {
	t.Helper()
	select {
	case e, ok := <-ch:
		if !ok {
			t.Fatal("stream closed")
		}
		return e
	case <-time.After(3 * time.Second):
		t.Fatal("no event")
	}
	return sse{}
}

func TestEvents(t *testing.T) {
	r := newRig(t)
	c := r.join(t)
	srv := httptest.NewServer(r.h)
	defer srv.Close()
	clin, leave := r.hub.Subscribe(tenantA, r.opened.Visit.ID, videovisits.HostRole)
	defer leave()

	req, _ := http.NewRequest("GET", srv.URL+Prefix+"events", nil)
	req.AddCookie(c)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("%d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	ch := make(chan sse, 16)
	go readEvents(t, bufio.NewScanner(resp.Body), ch)

	if e := next(t, ch); e.event != "status" || !strings.Contains(e.data, "waiting") {
		t.Fatalf("first event %+v", e)
	}
	select {
	case m := <-clin:
		if m.Type != TypePeer {
			t.Fatalf("host got %+v", m)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("host not told the guest connected")
	}
	if _, err := r.svc.Admit(context.Background(), hostActor(), r.opened.Visit.ID); err != nil {
		t.Fatal(err)
	}
	if e := next(t, ch); e.event != "status" || !strings.Contains(e.data, "in_progress") {
		t.Fatalf("admit event %+v", e)
	}
	if err := r.hub.Send(tenantA, r.opened.Visit.ID, videovisits.HostRole, Message{Type: TypeOffer, Data: json.RawMessage(`{"sdp":"synthetic"}`)}); err != nil {
		t.Fatal(err)
	}
	if e := next(t, ch); e.event != "signal" || !strings.Contains(e.data, `"offer"`) {
		t.Fatalf("signal event %+v", e)
	}
	if _, err := r.svc.End(context.Background(), hostActor(), r.opened.Visit.ID); err != nil {
		t.Fatal(err)
	}
	if e := next(t, ch); e.event != "status" || !strings.Contains(e.data, "ended") {
		t.Fatalf("end event %+v", e)
	}
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("stream kept going after the visit ended")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stream not closed")
	}
}

func TestEventsNeedSession(t *testing.T) {
	r := newRig(t)
	if rec := r.do("GET", Prefix+"events", "", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("%d", rec.Code)
	}
}

func TestICESourceGivesEachSideItsOwn(t *testing.T) {
	r := newRig(t)
	var asked []string
	src := func(visitID string, role videovisits.Role) []ICEServer {
		asked = append(asked, visitID+"/"+string(role))
		return []ICEServer{{URLs: []string{"turn:203.0.113.7:3478?transport=udp"}, Username: "SYNTH-" + string(role), Credential: "SYNTH-pw"}}
	}
	r.h.SetICE(src)
	body := `{"link":"` + link(r.opened.GuestSecret) + `"}`
	rec := r.do("POST", Prefix+"join", body, jsonHdr, nil)
	var st state
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || len(st.ICEServers) != 1 || st.ICEServers[0].Username != "SYNTH-guest" {
		t.Fatalf("join state %+v %v", st, err)
	}
	me := r.do("GET", Prefix+"me", "", nil, rec.Result().Cookies()[0])
	if err := json.Unmarshal(me.Body.Bytes(), &st); err != nil || len(st.ICEServers) != 1 || st.ICEServers[0].Username != "SYNTH-guest" {
		t.Fatalf("me state %+v %v", st, err)
	}
	s := r.staff(t)
	s.SetICE(src)
	got := staffDo(s, hostActor(), "GET", "/v1/videovisits/visits/"+r.opened.Visit.ID, "")
	if !strings.Contains(got.Body.String(), `"username":"SYNTH-host"`) {
		t.Fatalf("staff view: %s", got.Body.String())
	}
	want := r.opened.Visit.ID + "/guest"
	if len(asked) != 3 || asked[0] != want || asked[1] != want || asked[2] != r.opened.Visit.ID+"/host" {
		t.Fatalf("asked %q", asked)
	}
	// A source that gives nothing still gives a list.
	r.h.SetICE(func(string, videovisits.Role) []ICEServer { return nil })
	me = r.do("GET", Prefix+"me", "", nil, rec.Result().Cookies()[0])
	if !strings.Contains(me.Body.String(), `"iceServers":[]`) {
		t.Fatalf("nil source: %s", me.Body.String())
	}
}

func TestPageUsesTheLayersWordForTheHost(t *testing.T) {
	r := newRig(t)
	body := func() string { return r.do(http.MethodGet, Prefix, "", nil, nil).Body.String() }
	if b := body(); !strings.Contains(b, `data-host="host"`) {
		t.Fatalf("neutral page: %s", b)
	}
	r.h.SetWords(videovisits.Words{Host: "clinician"})
	if b := body(); !strings.Contains(b, `data-host="clinician"`) {
		t.Fatalf("clinical page: %s", b)
	}
	r.h.SetWords(videovisits.Words{Host: `x"><script>`})
	if b := body(); !strings.Contains(b, `data-host="host"`) || strings.Contains(b, "<script>") {
		t.Fatalf("bad words must fall back to neutral: %s", b)
	}
}
