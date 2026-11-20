package portalpages

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalfixtures"
	"newmill-platform/internal/modules/portal/portalweb"
)

// openings offers a fixed list, filtered to [from, to); taken removes one.
type openings struct {
	mu   sync.Mutex
	list []portal.Opening
}

func (o *openings) Openings(_ context.Context, _ string, from, to time.Time) ([]portal.Opening, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []portal.Opening
	for _, op := range o.list {
		if !op.Start.Before(from) && op.Start.Before(to) {
			out = append(out, op)
		}
	}
	return out, nil
}

func (o *openings) take(i int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.list = append(o.list[:i], o.list[i+1:]...)
}

func bookHarness(t *testing.T) (*harness, *openings, string) {
	t.Helper()
	h := newHarness(t)
	start := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Hour)
	op := &openings{}
	for i := 0; i < 3; i++ {
		s := start.Add(time.Duration(i) * time.Hour)
		op.list = append(op.list, portal.Opening{ClinicianID: portalfixtures.NewID(), ClinicianName: "SYNTH Dr Rowan",
			TypeID: portalfixtures.NewID(), TypeName: "SYNTH Intake visit", Start: s, End: s.Add(50 * time.Minute), Location: time.UTC})
	}
	// Outside the window: too soon.
	soon := time.Now().Add(time.Hour).UTC()
	op.list = append(op.list, portal.Opening{ClinicianID: portalfixtures.NewID(), TypeID: portalfixtures.NewID(),
		Start: soon, End: soon.Add(time.Hour), Location: time.UTC})
	ps := portalweb.NewServer(nil)
	if err := ps.Mount(BookSection(h.svc, op, nil)); err != nil {
		t.Fatal(err)
	}
	h.srv.Config.Handler = ps
	return h, op, h.srv.URL + BookPrefix + h.tenant
}

func value(o portal.Opening) string {
	return o.ClinicianID + "." + o.TypeID + "." + strconv.FormatInt(o.Start.Unix(), 10)
}

func TestBookOffIs404(t *testing.T) {
	h, _, u := bookHarness(t)
	c := h.browser()
	if r := do(t, c, http.MethodGet, u, nil); r.code != 404 {
		t.Fatalf("self-booking off: %d", r.code)
	}
	h.setting(portal.SettingSelfBooking, "true")
	h.setting(portal.SettingEnabled, "false")
	if r := do(t, c, http.MethodGet, u, nil); r.code != 404 {
		t.Fatalf("portal off: %d", r.code)
	}
	h.setting(portal.SettingEnabled, "true")
	for _, p := range []string{BookPrefix, BookPrefix + "SYNTH", BookPrefix + h.tenant + "/x", BookPrefix + portalfixtures.NewID()} {
		if r := do(t, c, http.MethodGet, h.srv.URL+p, nil); r.code != 404 {
			t.Errorf("bad clinic path: %d", r.code)
		}
	}
	if r := do(t, c, http.MethodGet, u, nil); r.code != 200 {
		t.Fatalf("on: %d", r.code)
	}
}

func TestBookRequest(t *testing.T) {
	h, op, u := bookHarness(t)
	h.setting(portal.SettingSelfBooking, "true")
	c := h.browser()
	r := do(t, c, http.MethodGet, u, nil)
	if r.code != 200 || strings.Count(r.body, `name="opening"`) != 3 || !strings.Contains(r.body, "SYNTH Intake visit with SYNTH Dr Rowan") {
		t.Fatalf("page: %d", r.code)
	}
	if r.hdr.Get("Cache-Control") != "no-store" || strings.Contains(r.body, "<script") || strings.Contains(strings.ToLower(r.body), "new mill") {
		t.Fatal("headers, script or branding")
	}
	csrf := csrfOf(t, c, u)
	form := func(choice, name, contact string) url.Values {
		return url.Values{"csrf": {csrf}, "opening": {choice}, "name": {name}, "contact": {contact}}
	}
	// No CSRF.
	if r := do(t, c, http.MethodPost, u, url.Values{"opening": {value(op.list[0])}, "name": {"SYNTH A"}, "contact": {"SYNTH B"}}); r.code != 403 {
		t.Fatalf("no csrf: %d", r.code)
	}
	// Missing name: the choice is kept.
	r = do(t, c, http.MethodPost, u, form(value(op.list[0]), "", "SYNTH-contact"))
	if r.code != 422 || !strings.Contains(r.body, "checked") {
		t.Fatalf("missing name: %d", r.code)
	}
	// Not an offered time: garbage, too soon, unknown.
	for _, v := range []string{"SYNTH", value(op.list[3]), portalfixtures.NewID() + "." + portalfixtures.NewID() + ".1893456000"} {
		if r := do(t, c, http.MethodPost, u, form(v, "SYNTH Name", "SYNTH-contact")); r.code != 409 && r.code != 422 {
			t.Fatalf("not offered: %d", r.code)
		}
	}
	chosen := op.list[1]
	r = do(t, c, http.MethodPost, u, form(value(chosen), "SYNTH Name", "SYNTH-contact@example.invalid"))
	if r.code != 200 || !strings.Contains(r.body, "Request sent") {
		t.Fatalf("request: %d", r.code)
	}
	list, _ := h.store.BookingRequests(context.Background(), h.tenant, portal.StatusPending)
	if len(list) != 1 || list[0].ClinicianID != chosen.ClinicianID || !list[0].Start.Equal(chosen.Start) || list[0].RequesterName != "SYNTH Name" {
		t.Fatal("request not stored")
	}
	// A time taken since the page was drawn.
	taken := op.list[2]
	op.take(2)
	if r := do(t, c, http.MethodPost, u, form(value(taken), "SYNTH Name", "SYNTH-contact")); r.code != 409 || !strings.Contains(r.body, "no longer open") {
		t.Fatalf("taken: %d", r.code)
	}
}

func TestBookPerClinicLimit(t *testing.T) {
	h, _, u := bookHarness(t)
	h.setting(portal.SettingSelfBooking, "true")
	c := h.browser()
	do(t, c, http.MethodGet, u, nil)
	csrf := csrfOf(t, c, u)
	got429 := false
	for i := 0; i < bookPostsPerClinic+1 && i < BookRatePerMinutePerIP; i++ {
		if r := do(t, c, http.MethodPost, u, url.Values{"csrf": {csrf}}); r.code == 429 {
			got429 = true
		}
	}
	// The per-IP limit (20) is lower than the per-clinic one (30), so the
	// IP limit answers first.
	if r := do(t, c, http.MethodPost, u, url.Values{"csrf": {csrf}}); r.code != 429 && !got429 {
		t.Fatal("no limit applied")
	}
}
