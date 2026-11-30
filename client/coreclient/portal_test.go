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
		case "POST /v1/portal/links/" + portalLinkID + "/revoke", "POST /v1/portal/booking-requests/" + portalReqID + "/decline":
			w.WriteHeader(http.StatusNoContent)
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
	if _, err := c.PortalBookingRequests(ctx, ""); !errors.Is(err, ErrNotSignedIn) || len(seen) != 0 {
		t.Fatal("a call without a session reached the server")
	}
	c.token = "SYNTH-token-portal"
	if err := c.RevokePortalLink(ctx, portalLinkID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if reqs, err := c.PortalBookingRequests(ctx, "pending"); err != nil || len(reqs) != 1 || reqs[0].StaffID != "SYNTH-staff" || !strings.Contains(seen[len(seen)-1], "?status=pending") {
		t.Fatalf("requests: %v", err)
	}
	_, err := c.ConfirmPortalBooking(ctx, portalReqID, portalClientID)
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
	err = c.DeclinePortalBooking(ctx, "../admin")
	if !errors.As(err, &api) || api.Status != http.StatusNotFound || strings.Contains(seen[len(seen)-1], "/v1/admin") {
		t.Fatalf("escape: %v %s", err, seen[len(seen)-1])
	}
}
