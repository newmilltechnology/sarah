package portalwire

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/modules/customers/custapi/custapitest"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalfixtures"
	"newmill-platform/internal/settings"
)

// getter is a BirthVerifier over a map of dates on file, as the customers
// module answers: not found for an unknown customer.
type getter map[string]time.Time

func (g getter) VerifyBirthDate(_ context.Context, job authz.SystemJob, tenantID, clientID string, dob time.Time) (bool, error) {
	onFile, ok := g[tenantID+"/"+clientID]
	if job.Check() != nil || !ok {
		return false, custapi.ErrNotFound
	}
	y, m, d := dob.Date()
	oy, om, od := onFile.Date()
	return y == oy && m == om && d == od, nil
}

type world struct {
	t       *testing.T
	built   Built
	mux     *http.ServeMux
	tenant  string
	client  string
	other   string
	birth   time.Time
	formID  string
	admin   authz.Actor
	desk    authz.Actor
	onTeam  authz.Actor
	offTeam authz.Actor
	fake    *custapitest.Fake
	set     *settings.Settings
}

func newWorld(t *testing.T) *world { return newWorldWith(t, nil) }

// newWorldWith builds the world, letting more change the inputs first.
func newWorldWith(t *testing.T, more func(w *world, in *Inputs)) *world {
	t.Helper()
	ctx := context.Background()
	w := &world{t: t, tenant: portalfixtures.NewID(), client: portalfixtures.NewID(), other: portalfixtures.NewID(),
		birth: time.Date(1979, 1, 30, 0, 0, 0, 0, time.UTC)}
	act := func(role authz.Role) authz.Actor {
		return authz.Actor{TenantID: w.tenant, UserID: portalfixtures.NewID(), Role: role, MFAVerified: true}
	}
	w.admin, w.desk, w.onTeam, w.offTeam = act(authz.RoleAdmin), act(authz.RoleFrontDesk), act(authz.RoleClinician), act(authz.RoleClinician)
	fake := custapitest.NewFake()
	for _, id := range []string{w.client, w.other} {
		if err := fake.AddClient(w.tenant, id, "SYNTH Client", custapi.StatusActive); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range []authz.Actor{w.admin, w.desk, w.onTeam, w.offTeam} {
		_ = fake.GrantVisibility(w.tenant, a, w.client)
	}
	_ = fake.AddCareTeamLink(w.tenant, w.onTeam.UserID, w.client)

	key := make([]byte, 32)
	_, _ = rand.Read(key)
	store, _ := portal.NewMemoryStore(key)
	reg := settings.NewRegistry()
	if err := reg.Register(portal.Settings()...); err != nil {
		t.Fatal(err)
	}
	set := &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
	_ = set.Set(ctx, w.tenant, portal.SettingEnabled, "true", w.admin.UserID, time.Now())
	in := Inputs{
		Store: store, Clients: fake,
		Births: getter{w.tenant + "/" + w.client: w.birth}, CareTeam: fake,
		Writer: audit.NewWriter(audit.NewMemoryStore()), Settings: set, PublicBaseURL: "https://127.0.0.1:8444/",
	}
	w.fake, w.set = fake, set
	if more != nil {
		more(w, &in)
	}
	b, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	w.built = b
	f := portalfixtures.SampleForm(w.tenant, time.Now())
	if err := store.InsertForm(ctx, f); err != nil {
		t.Fatal(err)
	}
	w.formID = f.ID
	// The tests stand in for the core's sign-in: the actor rides in a
	// context value set by call.
	w.mux = http.NewServeMux()
	for _, r := range b.Routes {
		h := r.Handler
		w.mux.HandleFunc(r.Pattern, func(rw http.ResponseWriter, req *http.Request) {
			h(rw, req, req.Context().Value(actorKey{}).(authz.Actor))
		})
	}
	return w
}

type actorKey struct{}

func (w *world) call(a authz.Actor, method, path string, body any) *httptest.ResponseRecorder {
	w.t.Helper()
	var raw []byte
	switch b := body.(type) {
	case nil:
	case string:
		raw = []byte(b)
	default:
		raw, _ = json.Marshal(b)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req = req.WithContext(context.WithValue(req.Context(), actorKey{}, a))
	rec := httptest.NewRecorder()
	w.mux.ServeHTTP(rec, req)
	return rec
}

func status(t *testing.T, rec *httptest.ResponseRecorder, want int, what string) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("%s: status %d, want %d (%s)", what, rec.Code, want, rec.Body.String())
	}
}

func (w *world) makeLink(a authz.Actor) (int, map[string]any) {
	rec := w.call(a, http.MethodPost, "/v1/portal/clients/"+w.client+"/links", map[string]any{"form_id": w.formID})
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestLinksByRole(t *testing.T) {
	w := newWorld(t)
	for name, c := range map[string]struct {
		a    authz.Actor
		want int
	}{"admin": {w.admin, 201}, "front desk": {w.desk, 201}, "clinician on team": {w.onTeam, 403}, "clinician off team": {w.offTeam, 403}} {
		code, out := w.makeLink(c.a)
		if code != c.want {
			t.Errorf("%s: %d", name, code)
		}
		if code == 201 {
			path, _ := out["path"].(string)
			url, _ := out["url"].(string)
			if !strings.HasPrefix(path, "/portal/intake/"+w.tenant+".") || url != "https://127.0.0.1:8444"+path {
				t.Errorf("%s: link %q %q", name, path, url)
			}
		}
	}
	// A client the caller cannot see, and one that is not there.
	status(t, w.call(w.desk, http.MethodPost, "/v1/portal/clients/"+w.other+"/links", map[string]any{"form_id": w.formID}), 403, "unseen client")
	status(t, w.call(w.desk, http.MethodPost, "/v1/portal/clients/SYNTH/links", map[string]any{"form_id": w.formID}), 404, "bad id")
	status(t, w.call(w.desk, http.MethodPost, "/v1/portal/clients/"+w.client+"/links", map[string]any{"form_id": portalfixtures.NewID()}), 400, "unknown form")
	status(t, w.call(w.desk, http.MethodPost, "/v1/portal/clients/"+w.client+"/links", map[string]any{"form_id": w.formID, "lifetime_days": 31}), 400, "too long")
	status(t, w.call(w.desk, http.MethodPost, "/v1/portal/clients/"+w.client+"/links", map[string]any{"form_id": w.formID, "SYNTH": 1}), 400, "unknown field")
	status(t, w.call(w.desk, http.MethodPost, "/v1/portal/clients/"+w.client+"/links", "{"), 400, "bad json")

	_, out := w.makeLink(w.desk)
	linkID, _ := out["link_id"].(string)
	status(t, w.call(w.onTeam, http.MethodPost, "/v1/portal/links/"+linkID+"/revoke", nil), 403, "clinician revoke")
	status(t, w.call(w.desk, http.MethodPost, "/v1/portal/links/"+linkID+"/revoke", nil), 204, "front desk revoke")
	status(t, w.call(w.desk, http.MethodPost, "/v1/portal/links/"+portalfixtures.NewID()+"/revoke", nil), 404, "unknown link")
	// A revoked link's page is gone.
	path, _ := out["path"].(string)
	rec := httptest.NewRecorder()
	w.built.Public.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	status(t, rec, 404, "revoked link page")
}

func TestSubmissionsByRole(t *testing.T) {
	w := newWorld(t)
	_, out := w.makeLink(w.desk)
	path, _ := out["path"].(string)
	// The link opens on the public listener.
	rec := httptest.NewRecorder()
	w.built.Public.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	status(t, rec, 200, "intake page")
	tenant, token, ok := portal.ParseLinkRef(strings.TrimPrefix(path, "/portal/intake/"))
	if !ok {
		t.Fatal("bad link path")
	}
	sub, err := w.built.Service.Submit(context.Background(), tenant, token, w.birth, portalfixtures.SampleAnswers())
	if err != nil {
		t.Fatal(err)
	}
	list := "/v1/portal/clients/" + w.client + "/submissions"
	for name, c := range map[string]struct {
		a    authz.Actor
		want int
	}{"admin": {w.admin, 200}, "front desk": {w.desk, 200}, "clinician on team": {w.onTeam, 200}, "clinician off team": {w.offTeam, 403}} {
		rec := w.call(c.a, http.MethodGet, list, nil)
		status(t, rec, c.want, "list "+name)
		if rec.Code == 200 && (strings.Contains(rec.Body.String(), "answers") || strings.Contains(rec.Body.String(), "SYNTH Sam") || !strings.Contains(rec.Body.String(), sub.ID)) {
			t.Errorf("list %s carries answers or misses the submission", name)
		}
	}
	read := "/v1/portal/submissions/" + sub.ID
	for name, c := range map[string]struct {
		a    authz.Actor
		want int
	}{"admin": {w.admin, 200}, "front desk": {w.desk, 403}, "clinician on team": {w.onTeam, 200}, "clinician off team": {w.offTeam, 403}} {
		rec := w.call(c.a, http.MethodGet, read, nil)
		status(t, rec, c.want, "read "+name)
		if rec.Code == 200 && !strings.Contains(rec.Body.String(), "SYNTH Sam") {
			t.Errorf("read %s lacks answers", name)
		}
		if rec.Code != 200 && strings.Contains(rec.Body.String(), "SYNTH") {
			t.Errorf("refusal %s carries data", name)
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("read %s cacheable", name)
		}
	}
	status(t, w.call(w.admin, http.MethodGet, "/v1/portal/submissions/"+portalfixtures.NewID(), nil), 404, "unknown submission")
	// Another clinic's admin sees nothing.
	stranger := authz.Actor{TenantID: portalfixtures.NewID(), UserID: portalfixtures.NewID(), Role: authz.RoleAdmin, MFAVerified: true}
	status(t, w.call(stranger, http.MethodGet, read, nil), 404, "other clinic read")
	status(t, w.call(stranger, http.MethodGet, list, nil), 403, "other clinic list")
}

func TestFormsByRole(t *testing.T) {
	w := newWorld(t)
	for _, a := range []authz.Actor{w.admin, w.desk, w.onTeam} {
		rec := w.call(a, http.MethodGet, "/v1/portal/forms", nil)
		status(t, rec, 200, "list forms")
		if !strings.Contains(rec.Body.String(), portalfixtures.SampleFormName) {
			t.Fatal("sample form missing")
		}
	}
	f := map[string]any{"name": "SYNTH Second form", "version": 1, "fields": []map[string]any{
		{"key": "q1", "label": "SYNTH Question", "kind": "text", "required": true},
	}}
	status(t, w.call(w.desk, http.MethodPost, "/v1/portal/forms", f), 403, "front desk add form")
	status(t, w.call(w.onTeam, http.MethodPost, "/v1/portal/forms", f), 403, "clinician add form")
	status(t, w.call(w.admin, http.MethodPost, "/v1/portal/forms", f), 201, "admin add form")
	status(t, w.call(w.admin, http.MethodPost, "/v1/portal/forms", f), 400, "repeat version")
	bad := map[string]any{"name": "SYNTH Bad", "version": 1, "fields": []map[string]any{{"key": "Bad Key", "label": "x", "kind": "text"}}}
	status(t, w.call(w.admin, http.MethodPost, "/v1/portal/forms", bad), 400, "bad form")
	withID := map[string]any{"id": portalfixtures.NewID(), "name": "SYNTH X", "version": 1, "fields": f["fields"]}
	status(t, w.call(w.admin, http.MethodPost, "/v1/portal/forms", withID), 400, "caller-chosen id")
}

func TestAdapters(t *testing.T) {
	ctx := context.Background()
	tenant, client := portalfixtures.NewID(), portalfixtures.NewID()
	dob := time.Date(2001, 5, 6, 0, 0, 0, 0, time.UTC)
	b := BirthDates{Clients: getter{tenant + "/" + client: dob}}
	if ok, err := b.VerifyBirthDate(ctx, tenant, client, dob); err != nil || !ok {
		t.Fatal("birth date")
	}
	if ok, err := b.VerifyBirthDate(ctx, tenant, client, dob.AddDate(0, 0, 1)); err != nil || ok {
		t.Fatal("wrong birth date matched")
	}
	if _, err := b.VerifyBirthDate(ctx, portalfixtures.NewID(), client, dob); !errors.Is(err, portal.ErrNoBirthDate) {
		t.Fatal("other clinic's customer")
	}
	if _, err := (BirthDates{}).VerifyBirthDate(ctx, tenant, client, dob); err == nil {
		t.Fatal("no check")
	}
	fake := custapitest.NewFake()
	a := authz.Actor{TenantID: tenant, UserID: portalfixtures.NewID(), Role: authz.RoleAdmin, MFAVerified: true}
	c := Clients{Reader: fake, CareTeam: fake}
	if ok, err := c.ClientVisible(ctx, a, client); ok || err != nil {
		t.Fatal("unknown client visible")
	}
	if ok, err := c.OnCareTeam(ctx, a, client); ok || err != nil {
		t.Fatal("unknown client care team")
	}
	if ok, _ := (Clients{}).ClientVisible(ctx, a, client); ok {
		t.Fatal("no reader allowed")
	}
	if _, err := Build(Inputs{}); err == nil {
		t.Fatal("empty inputs built")
	}
	if !notFound(custapi.ErrNotFound) || notFound(errors.New("SYNTH")) {
		t.Fatal("notFound")
	}
}

// A large realistic form still fits the core's 64 KiB module body cap.
func TestLargeFormFitsBodyCap(t *testing.T) {
	w := newWorld(t)
	var fields []map[string]any
	for i := 0; i < 60; i++ {
		fields = append(fields, map[string]any{
			"key": "q" + strings.Repeat("x", 3) + string(rune('a'+i%26)) + string(rune('a'+i/26)), "label": "SYNTH " + strings.Repeat("l", 300),
			"kind": "choice", "options": []string{"SYNTH one", "SYNTH two", "SYNTH three", "SYNTH four"},
		})
	}
	body, _ := json.Marshal(map[string]any{"name": "SYNTH Long form", "version": 1, "fields": fields})
	if len(body) >= 64<<10 {
		t.Fatalf("test form is %d bytes", len(body))
	}
	status(t, w.call(w.admin, http.MethodPost, "/v1/portal/forms", string(body)), 201, "large form")
	huge := `{"name":"SYNTH","version":1,"fields":[],"x":"` + strings.Repeat("a", 64<<10) + `"}`
	status(t, w.call(w.admin, http.MethodPost, "/v1/portal/forms", huge), 400, "oversize form")
}

func TestLinkListByRole(t *testing.T) {
	w := newWorld(t)
	_, out := w.makeLink(w.desk)
	linkID, _ := out["link_id"].(string)
	w.makeLink(w.admin)
	status(t, w.call(w.desk, http.MethodPost, "/v1/portal/links/"+linkID+"/revoke", nil), 204, "revoke")
	path := "/v1/portal/clients/" + w.client + "/links"
	for name, c := range map[string]struct {
		a    authz.Actor
		want int
	}{"admin": {w.admin, 200}, "front desk": {w.desk, 200}, "clinician on team": {w.onTeam, 403}} {
		rec := w.call(c.a, http.MethodGet, path, nil)
		status(t, rec, c.want, "links "+name)
		if rec.Code != 200 {
			continue
		}
		body := rec.Body.String()
		if strings.Count(body, `"link_id"`) != 2 || !strings.Contains(body, `"state":"revoked"`) || !strings.Contains(body, `"state":"open"`) ||
			strings.Contains(body, "/portal/intake/") || strings.Contains(body, "token") {
			t.Errorf("links %s: %s", name, body)
		}
	}
	status(t, w.call(w.desk, http.MethodGet, "/v1/portal/clients/"+w.other+"/links", nil), 403, "unseen client")
}
