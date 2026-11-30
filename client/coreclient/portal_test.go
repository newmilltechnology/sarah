//go:build !assembly || m_portal

package coreclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

const (
	portalClientID = "7a7a7a7a-0000-4000-8000-0000000000d1"
	portalFormID   = "7a7a7a7a-0000-4000-8000-0000000000f1"
	portalLinkID   = "7a7a7a7a-0000-4000-8000-0000000000a1"
	portalReqID    = "7a7a7a7a-0000-4000-8000-0000000000b1"
)

// portalServer answers the portal calls; seen collects "METHOD path body".
func portalServer(t *testing.T, seen *[]string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer SYNTH-token-portal" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		b, _ := io.ReadAll(r.Body)
		*seen = append(*seen, r.Method+" "+r.URL.RequestURI()+" "+string(b))
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/portal/forms":
			_, _ = io.WriteString(w, `[{"id":"`+portalFormID+`","name":"SYNTH Sample intake","version":1,"fields":[{"key":"q","label":"SYNTH Q","kind":"text","required":true}]}]`)
		case "POST /v1/portal/clients/" + portalClientID + "/links":
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"link_id":"`+portalLinkID+`","client_id":"`+portalClientID+`","form_id":"`+portalFormID+`","expires_at":"2026-11-27T12:00:00Z","path":"/portal/intake/x.y","url":"https://127.0.0.1:8444/portal/intake/x.y"}`)
		case "GET /v1/portal/clients/" + portalClientID + "/links":
			_, _ = io.WriteString(w, `[{"link_id":"`+portalLinkID+`","state":"open","created_at":"2026-11-20T12:00:00Z","expires_at":"2026-11-27T12:00:00Z"}]`)
		case "POST /v1/portal/links/" + portalLinkID + "/revoke", "POST /v1/portal/booking-requests/" + portalReqID + "/decline":
			w.WriteHeader(http.StatusNoContent)
		case "GET /v1/portal/clients/" + portalClientID + "/submissions":
			_, _ = io.WriteString(w, `[{"id":"s1","form_id":"`+portalFormID+`","form_version":1,"submitted_at":"2026-11-21T12:00:00Z"}]`)
		case "GET /v1/portal/submissions/s1":
			_, _ = io.WriteString(w, `{"id":"s1","form_id":"`+portalFormID+`","form_version":1,"submitted_at":"2026-11-21T12:00:00Z","answers":{"q":"SYNTH A"}}`)
		case "GET /v1/portal/booking-requests":
			_, _ = io.WriteString(w, `[{"id":"`+portalReqID+`","staff_id":"SYNTH-staff","status":"pending","requester_name":"SYNTH R","start":"2026-11-25T15:00:00Z","end":"2026-11-25T15:50:00Z"}]`)
		case "POST /v1/portal/booking-requests/" + portalReqID + "/confirm":
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"error":"invalid"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not_found"}`)
		}
	})
}

func TestPortalCalls(t *testing.T) {
	var seen []string
	c, _ := newClientForServer(t, portalServer(t, &seen))
	ctx := context.Background()
	if _, err := c.PortalForms(ctx); !errors.Is(err, ErrNotSignedIn) || len(seen) != 0 {
		t.Fatal("a call without a session reached the server")
	}
	c.token = "SYNTH-token-portal"
	forms, err := c.PortalForms(ctx)
	if err != nil || len(forms) != 1 || forms[0].Fields[0].Label != "SYNTH Q" {
		t.Fatalf("forms: %v", err)
	}
	link, err := c.MakePortalLink(ctx, portalClientID, portalFormID, 3)
	if err != nil || link.LinkID != portalLinkID || link.URL == "" || link.ExpiresAt.IsZero() {
		t.Fatalf("make link: %v", err)
	}
	if !strings.Contains(seen[len(seen)-1], `"lifetime_days":3`) || !strings.Contains(seen[len(seen)-1], `"form_id":"`+portalFormID+`"`) {
		t.Fatalf("make link body: %s", seen[len(seen)-1])
	}
	if _, err := c.MakePortalLink(ctx, portalClientID, portalFormID, 0); err != nil || strings.Contains(seen[len(seen)-1], "lifetime_days") {
		t.Fatal("default lifetime sent a lifetime")
	}
	if links, err := c.PortalLinks(ctx, portalClientID); err != nil || len(links) != 1 || links[0].State != "open" {
		t.Fatalf("links: %v", err)
	}
	if err := c.RevokePortalLink(ctx, portalLinkID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if subs, err := c.PortalSubmissions(ctx, portalClientID); err != nil || len(subs) != 1 {
		t.Fatalf("submissions: %v", err)
	}
	if sub, err := c.PortalSubmission(ctx, "s1"); err != nil || sub.Answers["q"] != "SYNTH A" {
		t.Fatalf("submission: %v", err)
	}
	if reqs, err := c.PortalBookingRequests(ctx, "pending"); err != nil || len(reqs) != 1 || reqs[0].StaffID != "SYNTH-staff" || !strings.Contains(seen[len(seen)-1], "?status=pending") {
		t.Fatalf("requests: %v", err)
	}
	_, err = c.ConfirmPortalBooking(ctx, portalReqID, portalClientID)
	var api *APIError
	if !errors.As(err, &api) || api.Status != http.StatusConflict {
		t.Fatalf("confirm conflict: %v", err)
	}
	var body map[string]string
	_ = json.Unmarshal([]byte(strings.SplitN(seen[len(seen)-1], " ", 3)[2]), &body)
	if body["customer_id"] != portalClientID {
		t.Fatal("confirm body")
	}
	if err := c.DeclinePortalBooking(ctx, portalReqID); err != nil {
		t.Fatalf("decline: %v", err)
	}
	// Ids are escaped into the path.
	_, err = c.PortalSubmission(ctx, "../admin")
	if !errors.As(err, &api) || api.Status != http.StatusNotFound || strings.Contains(seen[len(seen)-1], "/v1/admin") {
		t.Fatalf("escape: %v %s", err, seen[len(seen)-1])
	}
}
