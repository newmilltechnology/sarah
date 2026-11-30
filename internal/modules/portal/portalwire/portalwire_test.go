package portalwire

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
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
	// The links' purpose, as a module would register it: made, listed and
	// revoked under the portal's role gate rule for making a link (admin and
	// front desk, the client visible), about the one ref w.formID.
	gate := portal.RoleGate{Clients: Clients{Reader: fake, CareTeam: fake}}
	w.formID = portalfixtures.NewID()
	if err := b.Purposes.Register(portalfixtures.SynthPurposeDef(func(ctx context.Context, a authz.Actor, subjectID, _ string) error {
		ok, err := gate.Allow(ctx, a, portal.OpMakeLink, subjectID)
		if err != nil {
			return err
		}
		if !ok {
			return portal.ErrForbidden
		}
		return nil
	}, func(_ context.Context, _ authz.Actor, _, refID string) error {
		if refID != w.formID {
			return portal.ErrBadRequest
		}
		return nil
	})); err != nil {
		t.Fatal(err)
	}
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
	rec := w.call(a, http.MethodPost, "/v1/portal/links", map[string]any{"purpose": portalfixtures.SynthPurpose, "subject_id": w.client, "ref_id": w.formID})
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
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
