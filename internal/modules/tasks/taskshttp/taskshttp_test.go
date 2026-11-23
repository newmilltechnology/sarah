package taskshttp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/tasks"
	"newmill-platform/internal/modules/tasks/taskssvc"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

const (
	synthTenant = "7e7e7e7e-0000-4000-8000-000000000001"
	synthAdmin  = "7e7e7e7e-0000-4000-8000-0000000000a1"
	synthTech   = "7e7e7e7e-0000-4000-8000-0000000000e1"
	synthDesk   = "7e7e7e7e-0000-4000-8000-0000000000f1"
)

type policies struct{}

func (policies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}}, nil
}

func actor(id string, role authz.Role) authz.Actor {
	return authz.Actor{TenantID: synthTenant, UserID: id, Role: role, MFAVerified: true}
}

// mux mounts the routes as the server does, with a fixed actor per request
// taken from the X-Synth-Role header.
func mux(t *testing.T) *http.ServeMux {
	t.Helper()
	reg := tasks.NewRegistry()
	ok := func(context.Context, authz.Actor, string) error { return nil }
	if err := reg.AddOwner(tasks.Owner{Type: "property.unit", Class: phiguard.P1, Categories: []string{"plumbing"}, Approval: true,
		Exists: func(context.Context, string, string) error { return nil }, MayRead: ok, MayWrite: ok}); err != nil {
		t.Fatal(err)
	}
	store := taskssvc.NewMemoryStore()
	store.AddUser(synthTenant, synthTech, false, false)
	svc, err := taskssvc.New(store, policies{}, audit.NewWriter(audit.NewMemoryStore()), reg, func() time.Time {
		return time.Date(2026, 11, 23, 16, 0, 0, 0, time.UTC)
	})
	if err != nil {
		t.Fatal(err)
	}
	m := http.NewServeMux()
	actors := map[string]authz.Actor{"admin": actor(synthAdmin, authz.RoleAdmin), "tech": actor(synthTech, authz.RoleMaintenanceTech),
		"desk": actor(synthDesk, authz.RoleFrontDesk)}
	for _, r := range Routes(Deps{Tasks: svc}) {
		if !strings.Contains(r.Pattern, " /v1/tasks/") {
			t.Fatalf("route outside /v1/tasks: %s", r.Pattern)
		}
		h := r.Handler
		m.HandleFunc(r.Pattern, func(w http.ResponseWriter, req *http.Request) { h(w, req, actors[req.Header.Get("X-Synth-Role")]) })
	}
	return m
}

func do(t *testing.T, m *http.ServeMux, role, method, path string, body any, wantStatus int, out any) {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("X-Synth-Role", role)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		t.Fatalf("%s %s as %s: status %d, want %d: %s", method, path, role, rec.Code, wantStatus, rec.Body.String())
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
	}
}

func TestRoutesEndToEnd(t *testing.T) {
	m := mux(t)
	var it ItemJSON
	do(t, m, "desk", "POST", "/v1/tasks/items", map[string]any{"owner_type": "property.unit", "owner_id": "unit-1",
		"category": "plumbing", "title": "SYNTH drip", "priority": "normal"}, http.StatusCreated, &it)
	if it.Status != "pending" {
		t.Fatalf("opened %+v", it)
	}
	do(t, m, "desk", "POST", "/v1/tasks/items", map[string]any{"owner_type": "property.unit", "owner_id": "unit-1",
		"title": "SYNTH x", "priority": "normal", "extra": 1}, http.StatusBadRequest, nil)
	do(t, m, "desk", "POST", "/v1/tasks/items/"+it.ID+"/approve", map[string]any{"user_id": synthTech}, http.StatusForbidden, nil)
	do(t, m, "admin", "POST", "/v1/tasks/items/"+it.ID+"/approve", map[string]any{"user_id": synthTech}, http.StatusOK, &it)
	do(t, m, "desk", "GET", "/v1/tasks/items/"+it.ID, nil, http.StatusOK, &it)
	do(t, m, "desk", "GET", "/v1/tasks/items/not-a-uuid", nil, http.StatusNotFound, nil)
	var page struct {
		Items []ItemJSON `json:"items"`
	}
	do(t, m, "desk", "GET", "/v1/tasks/items?owner_type=property.unit&status=open", nil, http.StatusOK, &page)
	if len(page.Items) != 1 {
		t.Fatalf("list %+v", page)
	}
	do(t, m, "desk", "GET", "/v1/tasks/items?owner_type=property.unit&due_before=soon", nil, http.StatusBadRequest, nil)
	do(t, m, "desk", "POST", "/v1/tasks/items/"+it.ID+"/move", map[string]any{"to": "scheduled",
		"scheduled_for": "2026-11-25T09:00:00Z"}, http.StatusOK, &it)
	if it.ScheduledFor == nil {
		t.Fatalf("scheduled %+v", it)
	}
	do(t, m, "desk", "POST", "/v1/tasks/items/"+it.ID+"/comments", map[string]any{"body": "SYNTH note", "shared": true}, http.StatusCreated, nil)

	// The tech's own view: the core decision would refuse them the staff
	// routes, but their own work is served.
	do(t, m, "tech", "GET", "/v1/tasks/items/"+it.ID, nil, http.StatusNotFound, nil)
	var mine struct {
		Items []AssignedJSON `json:"items"`
	}
	do(t, m, "tech", "GET", "/v1/tasks/mine", nil, http.StatusOK, &mine)
	if len(mine.Items) != 1 || !mine.Items[0].AssignedToMe {
		t.Fatalf("mine %+v", mine)
	}
	var a AssignedJSON
	do(t, m, "tech", "POST", "/v1/tasks/mine/"+it.ID+"/move", map[string]any{"to": "in_progress"}, http.StatusOK, &a)
	do(t, m, "tech", "POST", "/v1/tasks/mine/"+it.ID+"/move", map[string]any{"to": "cancelled"}, http.StatusBadRequest, nil)
	do(t, m, "tech", "POST", "/v1/tasks/mine/"+it.ID+"/comments", map[string]any{"body": "SYNTH fixed"}, http.StatusCreated, nil)
	var cs struct {
		Comments []AssignedCommentJSON `json:"comments"`
	}
	do(t, m, "tech", "GET", "/v1/tasks/mine/"+it.ID+"/comments", nil, http.StatusOK, &cs)
	if len(cs.Comments) != 2 {
		t.Fatalf("comments %+v", cs)
	}

	var v VendorJSON
	do(t, m, "admin", "POST", "/v1/tasks/vendors", map[string]any{"name": "SYNTH Pipes Co", "trade": "plumbing"}, http.StatusCreated, &v)
	do(t, m, "desk", "POST", "/v1/tasks/vendors", map[string]any{"name": "SYNTH Desk Co"}, http.StatusForbidden, nil)
	do(t, m, "admin", "POST", "/v1/tasks/vendors/"+v.ID, map[string]any{"name": "SYNTH Pipes Co", "archived": true}, http.StatusOK, &v)
	if !v.Archived {
		t.Fatalf("vendor %+v", v)
	}
	var vs struct {
		Vendors []VendorJSON `json:"vendors"`
	}
	do(t, m, "desk", "GET", "/v1/tasks/vendors", nil, http.StatusOK, &vs)
	if len(vs.Vendors) != 1 {
		t.Fatalf("vendors %+v", vs)
	}
}

func TestOwnersRoute(t *testing.T) {
	m := mux(t)
	var out struct {
		Owners []OwnerJSON `json:"owners"`
	}
	do(t, m, "desk", http.MethodGet, "/v1/tasks/owners", nil, http.StatusOK, &out)
	if len(out.Owners) != 1 || out.Owners[0].Type != "property.unit" || out.Owners[0].Label != "property.unit" ||
		!out.Owners[0].Approval || len(out.Owners[0].Categories) != 1 {
		t.Fatalf("owners %+v", out.Owners)
	}
	do(t, m, "tech", http.MethodGet, "/v1/tasks/owners", nil, http.StatusNotFound, nil)
}
