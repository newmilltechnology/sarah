package portalpages

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalweb"
	"newmill-platform/internal/phiguard"
)

// TestIntakeOnLinkPath runs intake end to end on the generic path,
// /portal/l/{ref}, and shows the old path opens the same link.
func TestIntakeOnLinkPath(t *testing.T) {
	h := newHarness(t)
	h.prefix = LinkPrefix
	u, _ := h.link()
	old := strings.Replace(u, LinkPrefix, IntakePrefix, 1)
	c := h.browser()
	if r := do(t, c, http.MethodGet, u, nil); r.code != 200 || !strings.Contains(r.body, "Date of birth") {
		t.Fatalf("birth page on /portal/l/: %d", r.code)
	}
	if r := do(t, h.browser(), http.MethodGet, old, nil); r.code != 200 || !strings.Contains(r.body, "Date of birth") {
		t.Fatalf("same link on /portal/intake/: %d", r.code)
	}
	csrf := csrfOf(t, c, u)
	r := do(t, c, http.MethodPost, u, url.Values{"csrf": {csrf}, "step": {"birth"}, "birth_date": {"1988-07-03"}})
	if r.code != http.StatusSeeOther || !strings.Contains(strings.Join(r.hdr.Values("Set-Cookie"), "\n"), "Path="+LinkPrefix) {
		t.Fatalf("birth post: %d", r.code)
	}
	if r := do(t, c, http.MethodGet, u, nil); r.code != 200 || !strings.Contains(r.body, "SYNTH What brings you in?") {
		t.Fatalf("form page: %d", r.code)
	}
	if r := do(t, c, http.MethodPost, u, answersForm(csrf)); r.code != 200 || !strings.Contains(r.body, "Thank you") {
		t.Fatalf("submit: %d", r.code)
	}
	if subs, _ := h.store.SubmissionsForClient(context.Background(), h.tenant, h.client); len(subs) != 1 {
		t.Fatal("submission not stored")
	}
	for _, p := range []string{u, old} {
		if r := do(t, c, http.MethodGet, p, nil); r.code != http.StatusNotFound {
			t.Fatalf("used link: %d", r.code)
		}
	}
}

// noticeSeen is what the test purpose's Serve saw.
type noticeSeen struct {
	gets, posts int
	session     string
	completeErr []error
}

// registerNotice registers a P0 purpose with no verifier: its page says a
// fixed word on GET and completes the link on POST.
func registerNotice(t *testing.T, ps *portal.Purposes, seen *noticeSeen, writeErr error) {
	t.Helper()
	err := ps.Register(portal.Purpose{
		Key: "synth.notice", Label: "SYNTH notice", Verify: portal.VerifyNone, Shows: phiguard.P0,
		Authorize: func(context.Context, authz.Actor, string, string) error { return nil },
		CheckRef:  func(context.Context, authz.Actor, string, string) error { return nil },
		Policy:    portalweb.Policy{ScriptSelf: true},
		Serve: func(w http.ResponseWriter, r *http.Request, o portal.Opened) {
			seen.session = o.Session
			if r.Method == http.MethodPost {
				seen.posts++
				err := o.Complete(r.Context(), func(tx pgx.Tx) error { return writeErr })
				seen.completeErr = append(seen.completeErr, err)
				if err != nil {
					http.Error(w, "SYNTH not done", http.StatusConflict)
					return
				}
				_, _ = w.Write([]byte("SYNTH done"))
				return
			}
			seen.gets++
			_, _ = w.Write([]byte("SYNTH notice for " + o.Link.Purpose))
		},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (h *harness) noticeLink(t *testing.T) string {
	t.Helper()
	p, _ := h.purposes.Lookup("synth.notice")
	tok, l, err := h.svc.MakeLinkFor(context.Background(), h.staff, p, h.client, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if l.Verify != portal.VerifyNone || l.RefID != "" {
		t.Fatal("link did not copy its purpose")
	}
	return h.srv.URL + LinkPrefix + portal.LinkRef(h.tenant, tok)
}

// TestNoVerifierPurposeOpens: a P0 purpose with VerifyNone opens on its
// token alone, gets its own Policy headers, and completes once.
func TestNoVerifierPurposeOpens(t *testing.T) {
	h := newHarness(t)
	seen := &noticeSeen{}
	registerNotice(t, h.purposes, seen, nil)
	u := h.noticeLink(t)
	c := h.browser()
	r := do(t, c, http.MethodGet, u, nil)
	if r.code != 200 || r.body != "SYNTH notice for synth.notice" || seen.session != "" {
		t.Fatalf("open without verifier: %d", r.code)
	}
	if !strings.Contains(r.hdr.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatal("purpose policy not applied")
	}
	csrf := csrfOf(t, c, u)
	if r := do(t, c, http.MethodPost, u, url.Values{"csrf": {csrf}}); r.code != 200 || r.body != "SYNTH done" {
		t.Fatalf("complete: %d", r.code)
	}
	if r := do(t, c, http.MethodGet, u, nil); r.code != http.StatusNotFound || seen.gets != 1 {
		t.Fatalf("completed link opened again: %d", r.code)
	}
	// A birth step posted to a link with no such verifier is refused like
	// any other failure.
	u2 := h.noticeLink(t)
	if r := do(t, c, http.MethodPost, u2, url.Values{"csrf": {csrf}, "step": {"birth"}, "birth_date": {"1988-07-03"}}); r.code != 200 || !strings.Contains(r.body, "Date of birth") {
		t.Fatalf("birth step on a no-verifier link: %d", r.code)
	}
}

// TestCompleteFailingWriteLeavesLinkOpen: a write that fails leaves the
// link open, so the page can be tried again.
func TestCompleteFailingWriteLeavesLinkOpen(t *testing.T) {
	h := newHarness(t)
	seen := &noticeSeen{}
	boom := errors.New("SYNTH write failed")
	registerNotice(t, h.purposes, seen, boom)
	u := h.noticeLink(t)
	c := h.browser()
	do(t, c, http.MethodGet, u, nil)
	csrf := csrfOf(t, c, u)
	if r := do(t, c, http.MethodPost, u, url.Values{"csrf": {csrf}}); r.code != http.StatusConflict {
		t.Fatalf("failing write: %d", r.code)
	}
	if len(seen.completeErr) != 1 || !errors.Is(seen.completeErr[0], boom) {
		t.Fatal("Complete did not return the write's error")
	}
	if r := do(t, c, http.MethodGet, u, nil); r.code != 200 {
		t.Fatalf("link closed by a failing write: %d", r.code)
	}
}

// TestUnknownPurposeIsRefused: a link whose purpose this build does not
// register shows the same page as any failed link.
func TestUnknownPurposeIsRefused(t *testing.T) {
	h := newHarness(t)
	other := portal.NewPurposes()
	registerNotice(t, other, &noticeSeen{}, nil)
	p, _ := other.Lookup("synth.notice")
	tok, _, err := h.svc.MakeLinkFor(context.Background(), h.staff, p, h.client, "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	u := h.srv.URL + LinkPrefix + portal.LinkRef(h.tenant, tok)
	if r := do(t, h.browser(), http.MethodGet, u, nil); r.code != http.StatusNotFound || !strings.Contains(r.body, "Link not available") {
		t.Fatalf("unknown purpose: %d", r.code)
	}
}
