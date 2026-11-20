package propfield

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/processor/fakeproc"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
	"newmill-platform/internal/switches"
)

const (
	synthTenant = "7e7e7e7e-0000-4000-8000-000000000001"
	synthAdmin  = "7e7e7e7e-0000-4000-8000-0000000000a1"
	synthTech   = "7e7e7e7e-0000-4000-8000-0000000000e1"
	synthTech2  = "7e7e7e7e-0000-4000-8000-0000000000e2"
)

type policies struct{}

func (policies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}}, nil
}

type config struct{}

func (config) Config(ctx context.Context, tenantID string) (property.Config, error) {
	c := property.DefaultConfig()
	c.Enabled = true
	return c, nil
}

var (
	admin = authz.Actor{TenantID: synthTenant, UserID: synthAdmin, Role: authz.RoleAdmin, MFAVerified: true}
	tech  = authz.Actor{TenantID: synthTenant, UserID: synthTech, Role: authz.RoleMaintenanceTech, MFAVerified: true}
	tech2 = authz.Actor{TenantID: synthTenant, UserID: synthTech2, Role: authz.RoleMaintenanceTech, MFAVerified: true}
)

type harness struct {
	t   *testing.T
	mux *http.ServeMux
	as  authz.Actor
}

func (h *harness) do(method, path, ct, body string) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	return rec
}

// The phone pages: a tech sees their job with its address and not the
// resident, starts it, makes a media row for an upload, and marks it done;
// another tech and the office get nothing here.
func TestFieldPages(t *testing.T) {
	ctx := context.Background()
	store := propsvc.NewMemoryStore()
	store.AddStaff(synthTenant, synthTech)
	store.AddStaff(synthTenant, synthTech2)
	svc, err := propsvc.NewService(store, policies{}, audit.NewWriter(audit.NewMemoryStore()), fakeproc.New(), config{},
		func() time.Time { return time.Date(2026, 11, 20, 16, 0, 0, 0, time.UTC) })
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, mux: http.NewServeMux(), as: tech}
	for _, rt := range Routes(svc) {
		handler := rt.Handler
		h.mux.HandleFunc(rt.Pattern, func(w http.ResponseWriter, r *http.Request) { handler(w, r, h.as) })
	}

	p, err := svc.CreateProperty(ctx, admin, propsvc.PropertyInput{Name: "SYNTH Court", Street: "1 Example Way", City: "Testville", Kind: property.Residential})
	if err != nil {
		t.Fatal(err)
	}
	u, err := svc.CreateUnit(ctx, admin, p.ID, propsvc.UnitInput{Label: "2B", Status: property.Vacant, MarketRent: payments.Dollars(0)})
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.CreateResident(ctx, admin, propsvc.ResidentInput{FirstName: "SYNTH", LastName: "Residentname"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := svc.OpenRequest(ctx, admin, propsvc.RequestInput{UnitID: u.ID, ResidentID: res.ID, Category: property.Plumbing,
		Priority: property.Normal, Summary: "SYNTH drip <b>under</b> sink"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ApproveRequest(ctx, admin, r.ID, propsvc.Assignee{UserID: synthTech}); err != nil {
		t.Fatal(err)
	}

	list := h.do("GET", Prefix+"jobs", "", "")
	body := list.Body.String()
	if list.Code != 200 || !strings.Contains(body, "SYNTH drip &lt;b&gt;under&lt;/b&gt; sink") || !strings.Contains(body, "1 Example Way") ||
		!strings.Contains(body, `src="`+ScriptPath+`"`) || strings.Contains(body, "Residentname") {
		t.Fatalf("jobs %d %s", list.Code, body)
	}
	if list.Header().Get("Cache-Control") != "no-store" {
		t.Error("jobs page may be cached")
	}
	job := h.do("GET", Prefix+"jobs/"+r.ID, "", "")
	if job.Code != 200 || !strings.Contains(job.Body.String(), `data-job="`+r.ID+`"`) || !strings.Contains(job.Body.String(), "Start job") ||
		strings.Contains(job.Body.String(), "Residentname") {
		t.Fatalf("job %d %s", job.Code, job.Body.String())
	}
	for _, path := range []string{Prefix + "jobs/not-a-uuid", Prefix + "jobs/" + synthAdmin} {
		if c := h.do("GET", path, "", "").Code; c != 404 {
			t.Errorf("%s: %d", path, c)
		}
	}

	// A media row for the upload that follows.
	start := h.do("POST", Prefix+"jobs/"+r.ID+"/media", "application/json", `{"kind":"photo","phase":"before","latitude":21.3,"longitude":-157.8,"accuracy_m":9}`)
	var m mediaReply
	if start.Code != 201 || json.Unmarshal(start.Body.Bytes(), &m) != nil || m.ID == "" || m.Module != propsvc.UploadModule || m.UploadKind != propsvc.KindRequestPhoto {
		t.Fatalf("media start %d %s", start.Code, start.Body.String())
	}
	for _, bad := range []struct{ ct, body string }{
		{"application/json", `{"kind":"photo","phase":"before","latitude":21.3}`},
		{"application/json", `{"kind":"photo","phase":"before","extra":1}`},
		{"application/json", `{"kind":"audio","phase":"before"}`},
		{"text/plain", `{"kind":"photo","phase":"before"}`},
	} {
		if c := h.do("POST", Prefix+"jobs/"+r.ID+"/media", bad.ct, bad.body).Code; c != 400 {
			t.Errorf("bad media %s %s: %d", bad.ct, bad.body, c)
		}
	}
	if c := h.do("POST", Prefix+"jobs/"+r.ID+"/media", "application/json", `{"kind":"video","phase":"after"}`).Code; c != 201 {
		t.Errorf("media without location: %d", c)
	}

	// Moves.
	form := func(to string) *httptest.ResponseRecorder {
		return h.do("POST", Prefix+"jobs/"+r.ID+"/move", "application/x-www-form-urlencoded", url.Values{"to": {to}}.Encode())
	}
	if c := form("cancelled").Code; c != 400 {
		t.Errorf("move to cancelled: %d", c)
	}
	if rec := form("in_progress"); rec.Code != 303 || rec.Header().Get("Location") != Prefix+"jobs/"+r.ID {
		t.Fatalf("start %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if strings.Contains(h.do("GET", Prefix+"jobs/"+r.ID, "", "").Body.String(), "Start job") {
		t.Error("a started job offers start")
	}

	// Another tech, and the office, get nothing.
	h.as = tech2
	if c := h.do("GET", Prefix+"jobs/"+r.ID, "", "").Code; c != 404 {
		t.Errorf("another tech read the job: %d", c)
	}
	if c := h.do("POST", Prefix+"jobs/"+r.ID+"/media", "application/json", `{"kind":"photo","phase":"after"}`).Code; c != 404 {
		t.Errorf("another tech added media: %d", c)
	}
	h.as = admin
	if c := h.do("GET", Prefix+"jobs", "", "").Code; c != 403 {
		t.Errorf("office on the phone pages: %d", c)
	}
	h.as = tech

	if rec := form("done"); rec.Code != 303 || rec.Header().Get("Location") != Prefix+"jobs" {
		t.Fatalf("done %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if c := h.do("GET", Prefix+"jobs/"+r.ID, "", "").Code; c != 404 {
		t.Errorf("a finished job still opens: %d", c)
	}
	if !strings.Contains(h.do("GET", Prefix+"jobs", "", "").Body.String(), "No open jobs") {
		t.Error("finished job still listed")
	}

	js := h.do("GET", ScriptPath, "", "")
	if js.Code != 200 || !strings.HasPrefix(js.Header().Get("Content-Type"), "text/javascript") || !strings.Contains(js.Body.String(), UploadsPath) {
		t.Errorf("script %d %s", js.Code, js.Header().Get("Content-Type"))
	}
}
