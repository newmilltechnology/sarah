package portalpages

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// verified opens link u in browser c and passes its date of birth, so c
// holds a session for that link.
func (h *harness) verified(t *testing.T, c *http.Client, u string) string {
	t.Helper()
	do(t, c, http.MethodGet, u, nil)
	csrf := csrfOf(t, c, u)
	if r := do(t, c, http.MethodPost, u, url.Values{"csrf": {csrf}, "step": {"birth"}, "birth_date": {"1988-07-03"}}); r.code != http.StatusSeeOther {
		t.Fatalf("birth post: %d", r.code)
	}
	return csrf
}

// refusedSubmit posts the answers to u with c and wants the date-of-birth
// page back, no submission stored and the link of tok still open.
func (h *harness) refusedSubmit(t *testing.T, c *http.Client, u, csrf, tok, what string) {
	t.Helper()
	r := do(t, c, http.MethodPost, u, answersForm(csrf))
	if r.code != 200 || !strings.Contains(r.body, "Date of birth") || strings.Contains(r.body, "Thank you") {
		t.Fatalf("%s: %d", what, r.code)
	}
	if subs, _ := h.store.SubmissionsForClient(context.Background(), h.tenant, h.client); len(subs) != 0 {
		t.Fatalf("%s: a submission was stored", what)
	}
	if _, err := h.svc.Check(context.Background(), h.tenant, tok); err != nil {
		t.Fatalf("%s: the link was used: %v", what, err)
	}
}

// TestSubmitOnExpiredSession: a session past its 30 minutes no longer
// opens the form: a submit on it gets the date-of-birth page, stores
// nothing and leaves the link open, on /portal/l/ and on the /portal/intake/
// alias alike.
func TestSubmitOnExpiredSession(t *testing.T) {
	for _, prefix := range []string{LinkPrefix, IntakePrefix} {
		t.Run(strings.Trim(prefix, "/"), func(t *testing.T) {
			h := newHarness(t)
			h.prefix = prefix
			u, tok := h.link()
			c := h.browser()
			csrf := h.verified(t, c, u)
			// Just inside the 30 minutes the form still opens.
			h.skew.Store(int64(sessionMaxAge - time.Second))
			if r := do(t, c, http.MethodGet, u, nil); r.code != 200 || !strings.Contains(r.body, "SYNTH What brings you in?") {
				t.Fatalf("form inside 30 minutes: %d", r.code)
			}
			h.skew.Store(int64(sessionMaxAge + time.Minute))
			h.refusedSubmit(t, c, u, csrf, tok, "expired session")
		})
	}
}

// TestSubmitOnAnotherLinksSession: a session cookie a person got for one
// link does not submit on another: the date-of-birth page comes back, no
// submission is stored and neither link is used, on /portal/l/ and on the
// /portal/intake/ alias alike.
func TestSubmitOnAnotherLinksSession(t *testing.T) {
	for _, prefix := range []string{LinkPrefix, IntakePrefix} {
		t.Run(strings.Trim(prefix, "/"), func(t *testing.T) {
			h := newHarness(t)
			h.prefix = prefix
			uA, tokA := h.link()
			uB, tokB := h.link()
			c := h.browser()
			csrf := h.verified(t, c, uA)
			pu, _ := url.Parse(uB)
			hasSession := false
			for _, ck := range c.Jar.Cookies(pu) {
				hasSession = hasSession || ck.Name == sessionCookie
			}
			if !hasSession {
				t.Fatal("the browser does not send link A's session to link B: the test proves nothing")
			}
			h.refusedSubmit(t, c, uB, csrf, tokB, "another link's session")
			if _, err := h.svc.Check(context.Background(), h.tenant, tokA); err != nil {
				t.Fatalf("link A was used: %v", err)
			}
		})
	}
}
