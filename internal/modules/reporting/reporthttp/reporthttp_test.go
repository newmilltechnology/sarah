package reporthttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/reporting"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

const fCount = "reporthttp_test.count"

func init() { phiguard.Register(fCount, phiguard.P0) }

const (
	tenantA = "11111111-1111-4111-8111-111111111111"
	userA   = "33333333-3333-4333-8333-333333333333"
)

type pol struct{}

func (pol) Policy(_ context.Context, id string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: id, Switches: switches.Defaults()}}, nil
}

type aud struct{ n int }

func (a *aud) Record(context.Context, audit.Event) error { a.n++; return nil }

func routes(t *testing.T) (map[string]apihttp.Handler, *aud) {
	t.Helper()
	reg := reporting.NewRegistry()
	err := reg.Add(reporting.Report{ID: "scheduling.count", Module: "scheduling", Title: "SYNTH", Kind: reporting.KindMetric,
		Columns: []reporting.Column{{Key: "n", Field: fCount, Label: "Count"}}, Roles: []authz.Role{authz.RoleAdmin},
		Run: func(context.Context, authz.Actor, map[string]string, int) (reporting.Rows, error) {
			return reporting.Rows{Columns: []string{"n"}, Values: [][]string{{"7"}}}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	a := &aud{}
	svc, err := reporting.New(reg, pol{}, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]apihttp.Handler{}
	for _, r := range Routes(Deps{Reports: svc, Clock: func() time.Time { return time.Date(2026, 11, 23, 1, 0, 0, 0, time.UTC) }}) {
		out[r.Pattern] = r.Handler
	}
	return out, a
}

var admin = authz.Actor{TenantID: tenantA, UserID: userA, Role: authz.RoleAdmin, MFAVerified: true}

func post(h apihttp.Handler, body string, a authz.Actor) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h(w, r, a)
	return w
}

func TestRoutesFollowService(t *testing.T) {
	if got := Routes(Deps{}); len(got) != 0 {
		t.Fatalf("no service, %d routes", len(got))
	}
	rs, _ := routes(t)
	if len(rs) != 4 {
		t.Fatalf("%d routes", len(rs))
	}
}

func TestRunAndExport(t *testing.T) {
	rs, a := routes(t)
	w := post(rs["POST /v1/reports/run"], `{"id":"scheduling.count"}`, admin)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("run %d", w.Code)
	}
	var got struct {
		Columns []string   `json:"columns"`
		Rows    [][]string `json:"rows"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Rows[0][0] != "7" {
		t.Errorf("run body %s", w.Body)
	}
	w = post(rs["POST /v1/reports/export"], `{"id":"scheduling.count","params":{}}`, admin)
	if w.Code != http.StatusOK || w.Body.String() != "n\r\n7\r\n" {
		t.Fatalf("export %d %q", w.Code, w.Body)
	}
	if cd := w.Header().Get("Content-Disposition"); cd != `attachment; filename="scheduling.count-2026-11-23.csv"` {
		t.Errorf("disposition %q", cd)
	}
	if a.n != 2 {
		t.Errorf("%d audit events", a.n)
	}
}

func TestRefusals(t *testing.T) {
	rs, _ := routes(t)
	if w := post(rs["POST /v1/reports/run"], `{"id":"scheduling.count","extra":1}`, admin); w.Code != http.StatusBadRequest {
		t.Errorf("unknown field %d", w.Code)
	}
	if w := post(rs["POST /v1/reports/run"], `{}`, admin); w.Code != http.StatusBadRequest {
		t.Errorf("no id %d", w.Code)
	}
	front := admin
	front.Role = authz.RoleFrontDesk
	if w := post(rs["POST /v1/reports/export"], `{"id":"scheduling.count"}`, front); w.Code != http.StatusNotFound || w.Header().Get("Content-Disposition") != "" {
		t.Errorf("other role %d", w.Code)
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	rs["GET /v1/reports"](w, r, front)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"reports":[]`) {
		t.Errorf("list %d %s", w.Code, w.Body)
	}
}
