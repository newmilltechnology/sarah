//go:build !assembly || m_videovisits

package coreclient

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

const teleVisitID = "7a7a7a7a-0000-4000-8000-0000000000e1"

func teleServer(seen *[]string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer SYNTH-token-tele" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		b, _ := io.ReadAll(r.Body)
		*seen = append(*seen, r.Method+" "+r.URL.Path+" "+string(b))
		w.Header().Set("Content-Type", "application/json")
		base := "/v1/videovisits/visits/" + teleVisitID
		if r.Method == http.MethodGet && r.URL.Path == "/v1/videovisits/visits" {
			if r.URL.Query().Get("appointment_id") != "a b" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = io.WriteString(w, `{"id":"`+teleVisitID+`","status":"waiting","iceServers":[]}`)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/videovisits/visits":
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":"`+teleVisitID+`","appointmentId":"a","status":"scheduled","iceServers":[],"guestLink":"https://127.0.0.1:8444/portal/visit/t.SYNTH"}`)
		case "GET " + base, "POST " + base + "/admit", "POST " + base + "/end":
			_, _ = io.WriteString(w, `{"id":"`+teleVisitID+`","status":"in_progress","iceServers":[]}`)
		case "POST " + base + "/signal":
			w.WriteHeader(http.StatusNoContent)
		case "GET " + base + "/events":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "event: status\ndata: {\"status\":\"waiting\"}\n\n")
			w.(http.Flusher).Flush()
			time.Sleep(50 * time.Millisecond)
			_, _ = io.WriteString(w, "event: signal\ndata: {\"type\":\"ready\"}\n\n")
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not_found"}`)
		}
	})
}

func TestVideoVisitsCalls(t *testing.T) {
	var seen []string
	c, _ := newClientForServer(t, teleServer(&seen))
	ctx := context.Background()
	if _, err := c.OpenVisit(ctx, "a"); !errors.Is(err, ErrNotSignedIn) {
		t.Fatal("a call without a session reached the server")
	}
	if _, err := c.VisitEvents(ctx, teleVisitID); !errors.Is(err, ErrNotSignedIn) {
		t.Fatal("events without a session")
	}
	c.token = "SYNTH-token-tele"
	v, err := c.OpenVisit(ctx, "a")
	if err != nil || v.ID != teleVisitID || v.GuestLink == "" || !strings.Contains(seen[0], `"appointmentId":"a"`) {
		t.Fatalf("open: %v", err)
	}
	for _, f := range []func(context.Context, string) (Visit, error){c.GetVisit, c.AdmitVisit, c.EndVisit} {
		if v, err := f(ctx, teleVisitID); err != nil || v.Status != "in_progress" {
			t.Fatalf("visit call: %v", err)
		}
	}
	if v, err := c.FindVisit(ctx, "a b"); err != nil || v.ID != teleVisitID || v.Status != "waiting" {
		t.Fatalf("find: %+v %v", v, err)
	}
	var nf *APIError
	if _, err := c.FindVisit(ctx, "other"); !errors.As(err, &nf) || nf.Status != http.StatusNotFound {
		t.Fatalf("find other: %v", err)
	}
	big := `{"type":"offer","data":{"sdp":"` + strings.Repeat("a", 20000) + `"}}`
	if err := c.VisitSignal(ctx, teleVisitID, []byte(big)); err != nil {
		t.Fatalf("signal: %v", err)
	}
	if err := c.VisitSignal(ctx, teleVisitID, []byte("nope")); err == nil {
		t.Fatal("non-JSON signal sent")
	}
	body, err := c.VisitEvents(ctx, teleVisitID)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	defer body.Close()
	sc := bufio.NewScanner(body)
	var lines []string
	for sc.Scan() {
		if l := sc.Text(); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) != 4 || lines[3] != `data: {"type":"ready"}` {
		t.Fatalf("stream %q", lines)
	}
	var api *APIError
	if _, err := c.VisitEvents(ctx, "missing"); !errors.As(err, &api) || api.Status != http.StatusNotFound {
		t.Fatalf("missing: %v", err)
	}
}
