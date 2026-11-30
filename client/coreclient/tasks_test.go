//go:build !assembly || m_tasks

package coreclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"
)

// taskServer answers the tasks routes and records each call as
// "METHOD path?query body".
type taskServer struct {
	mu    sync.Mutex
	calls []string
}

func (s *taskServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.calls = append(s.calls, r.Method+" "+r.URL.RequestURI()+" "+string(b))
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/v1/tasks/owners":
		_, _ = io.WriteString(w, `{"owners":[{"type":"property.unit","label":"Unit work","categories":["plumbing"],"approval":true}]}`)
	case "/v1/tasks/items":
		_, _ = io.WriteString(w, `{"items":[{"id":"i1","title":"SYNTH Leak","status":"pending","created_at":"2026-11-22T09:00:00Z"}]}`)
	case "/v1/tasks/mine":
		_, _ = io.WriteString(w, `{"items":[{"id":"i1","title":"SYNTH Leak","status":"open","place_label":"SYNTH 1A"}]}`)
	case "/v1/tasks/vendors/v1/members":
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `{"user_ids":["u9"]}`)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case "/v1/tasks/members/u9/remove":
		w.WriteHeader(http.StatusNoContent)
	case "/v1/tasks/items/i1/move", "/v1/tasks/items/i1/approve":
		_, _ = io.WriteString(w, `{"id":"i1","status":"open"}`)
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":"not_found"}`)
	}
}

func TestTaskCalls(t *testing.T) {
	srv := &taskServer{}
	c, _ := newClientForServer(t, srv)
	ctx := context.Background()
	if _, err := c.TaskOwners(ctx); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("signed out: %v", err)
	}
	c.token = "SYNTH-token-tasks"
	owners, err := c.TaskOwners(ctx)
	if err != nil || len(owners) != 1 || owners[0].Label != "Unit work" || !owners[0].Approval {
		t.Fatalf("owners %+v %v", owners, err)
	}
	items, err := c.TaskItems(ctx, "property.unit", true)
	if err != nil || len(items) != 1 || items[0].Title != "SYNTH Leak" {
		t.Fatalf("items %+v %v", items, err)
	}
	at := time.Date(2026, 11, 24, 10, 30, 0, 0, time.UTC)
	if it, err := c.MoveTask(ctx, "i1", TaskMove{To: "scheduled", ScheduledFor: &at}); err != nil || it.Status != "open" {
		t.Fatalf("move %+v %v", it, err)
	}
	if _, err := c.ApproveTask(ctx, "i1", "", "v1"); err != nil {
		t.Fatal(err)
	}
	ids, err := c.TaskVendorMembers(ctx, "v1")
	if err != nil || len(ids) != 1 || ids[0] != "u9" {
		t.Fatalf("members %v %v", ids, err)
	}
	if err := c.AddTaskVendorMember(ctx, "v1", "u9"); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveTaskVendorMember(ctx, "u9"); err != nil {
		t.Fatal(err)
	}
	mine, err := c.MyTasks(ctx)
	if err != nil || len(mine) != 1 || mine[0].PlaceLabel != "SYNTH 1A" {
		t.Fatalf("mine %+v %v", mine, err)
	}
	var api *APIError
	if _, err := c.TaskItem(ctx, "missing"); !errors.As(err, &api) || api.Status != 404 {
		t.Fatalf("missing item: %v", err)
	}
	want := []string{
		"GET /v1/tasks/owners ",
		"GET /v1/tasks/items?open=1&owner_type=property.unit ",
		`POST /v1/tasks/items/i1/move {"to":"scheduled","scheduled_for":"2026-11-24T10:30:00Z"}`,
		`POST /v1/tasks/items/i1/approve {"user_id":"","vendor_id":"v1"}`,
		"GET /v1/tasks/vendors/v1/members ",
		`POST /v1/tasks/vendors/v1/members {"user_id":"u9"}`,
		"POST /v1/tasks/members/u9/remove ",
		"GET /v1/tasks/mine ",
		"GET /v1/tasks/items/missing ",
	}
	if len(srv.calls) != len(want) {
		t.Fatalf("calls %q", srv.calls)
	}
	for i := range want {
		if srv.calls[i] != want[i] {
			t.Errorf("call %d = %q, want %q", i, srv.calls[i], want[i])
		}
	}
	// An id with a slash stays one path segment.
	_, _ = c.TaskItem(ctx, "a/b")
	if got := srv.calls[len(srv.calls)-1]; got != "GET /v1/tasks/items/a%2Fb " {
		t.Errorf("escaped id = %q", got)
	}
}
