package milhttp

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
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/mileage"
)

func TestTripsOverHTTP(t *testing.T) {
	id := func() string {
		v, err := ids.NewUUID()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	tenant := id()
	office := authz.Actor{TenantID: tenant, UserID: id(), Role: authz.RoleAdmin, MFAVerified: true}
	drv := authz.Actor{TenantID: tenant, UserID: id(), Role: authz.RoleFrontDesk, MFAVerified: true}
	dir := users.NewMemoryStore()
	if err := dir.Create(context.Background(), users.User{ID: drv.UserID, TenantID: tenant, Email: "d@example.invalid",
		DisplayName: "SYNTH driver", Role: drv.Role, PasswordHash: "SYNTH-not-a-hash", Synthetic: true}); err != nil {
		t.Fatal(err)
	}
	anchor := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	svc, err := mileage.New(mileage.Deps{Store: mileage.NewMemoryStore(), Writer: audit.NewWriter(audit.NewMemoryStore()),
		FieldKey: bytes.Repeat([]byte{2}, 32), Driver: mileage.DefaultDriver, Staff: dir,
		Config: func(context.Context, string) (mileage.Config, error) {
			return mileage.Config{Unit: mileage.UnitKm, Rate: 600, Commute: 0, Pay: mileage.Biweekly, Anchor: anchor, Loc: time.UTC}, nil
		},
		Now: func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	var actor authz.Actor
	for _, rt := range Routes(svc) {
		rt := rt
		if !strings.Contains(rt.Pattern, " /v1/mileage/") {
			t.Fatalf("route %q", rt.Pattern)
		}
		mux.HandleFunc(rt.Pattern, func(w http.ResponseWriter, r *http.Request) { rt.Handler(w, r, actor) })
	}
	do := func(a authz.Actor, method, path, body string) *httptest.ResponseRecorder {
		actor = a
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	w := do(drv, "POST", "/v1/mileage/trips", `{"date":"2026-11-30","tenths":125,"from":"SYNTH a","to":"SYNTH b","purpose":"Supplier run"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("add %d %s", w.Code, w.Body)
	}
	var out struct {
		Trip mileage.Trip `json:"trip"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if w := do(drv, "PUT", "/v1/mileage/trips/"+out.Trip.ID, `{"version":1,"date":"2026-11-30","tenths":130,"purpose":"Supplier run"}`); w.Code != http.StatusOK {
		t.Fatalf("update %d", w.Code)
	}
	if w := do(drv, "POST", "/v1/mileage/trips/"+out.Trip.ID+"/void", `{"version":1}`); w.Code != http.StatusConflict {
		t.Fatalf("stale void %d", w.Code)
	}
	if w := do(drv, "GET", "/v1/mileage/summary", ""); w.Code != http.StatusForbidden {
		t.Fatalf("driver summary %d", w.Code)
	}
	if w := do(office, "POST", "/v1/mileage/paid", `{"user_id":"`+drv.UserID+`","period":"2026-11-18"}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"paid":1`) {
		t.Fatalf("paid %d %s", w.Code, w.Body)
	}
	w = do(office, "GET", "/v1/mileage/export?period=2026-11-18", "")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/csv; charset=utf-8" || !strings.Contains(w.Body.String(), "SYNTH driver") ||
		!strings.Contains(w.Body.String(), "13.0,0.0,13.0,7.80,paid") {
		t.Fatalf("export %d %q", w.Code, w.Body)
	}
	if w := do(drv, "GET", "/v1/mileage/mine?period=bad", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("bad period %d", w.Code)
	}
}
