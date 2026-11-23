package portalwire

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalapi"
	"newmill-platform/internal/modules/portal/portalfixtures"
	"newmill-platform/internal/phiguard"
)

func (w *world) makePurposeLink(a authz.Actor, body map[string]any) (int, map[string]any) {
	rec := w.call(a, http.MethodPost, "/v1/portal/links", body)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

// TestGenericLinksByRole: POST /v1/portal/links for intake is gated as the
// intake route always was (intake's Authorize: admin and front desk, the
// client visible), answers the generic shape with a /portal/l/ path, and
// the subject's list shows it, status only.
func TestGenericLinksByRole(t *testing.T) {
	w := newWorld(t)
	intake := map[string]any{"purpose": portal.PurposeIntake, "subject_id": w.client, "ref_id": w.formID}
	for name, c := range map[string]struct {
		a    authz.Actor
		want int
	}{"admin": {w.admin, 201}, "front desk": {w.desk, 201}, "clinician on team": {w.onTeam, 403}, "clinician off team": {w.offTeam, 403}} {
		code, out := w.makePurposeLink(c.a, intake)
		if code != c.want {
			t.Fatalf("%s: %d", name, code)
		}
		if code != 201 {
			continue
		}
		path, _ := out["path"].(string)
		if out["purpose"] != portal.PurposeIntake || out["subject_id"] != w.client || out["ref_id"] != w.formID ||
			!strings.HasPrefix(path, "/portal/l/") || out["url"] != "https://127.0.0.1:8444"+path {
			t.Fatalf("%s: answer %v", name, out)
		}
	}
	unseen := map[string]any{"purpose": portal.PurposeIntake, "subject_id": w.other, "ref_id": w.formID}
	if code, _ := w.makePurposeLink(w.desk, unseen); code != 403 {
		t.Fatalf("client the desk may not see: %d", code)
	}

	rec := w.call(w.desk, http.MethodGet, "/v1/portal/subjects/"+w.client+"/links?purpose="+portal.PurposeIntake, nil)
	status(t, rec, 200, "subject links")
	body := rec.Body.String()
	if strings.Count(body, `"link_id"`) != 2 || !strings.Contains(body, `"purpose":"portal.intake"`) ||
		strings.Contains(body, "/portal/") || strings.Contains(body, "token") {
		t.Fatalf("subject links: %s", body)
	}
	status(t, w.call(w.desk, http.MethodGet, "/v1/portal/subjects/"+w.client+"/links", nil), 200, "every purpose")
	status(t, w.call(w.onTeam, http.MethodGet, "/v1/portal/subjects/"+w.client+"/links?purpose="+portal.PurposeIntake, nil), 403, "clinician list")
	status(t, w.call(w.desk, http.MethodGet, "/v1/portal/subjects/"+w.client+"/links?purpose=synth.nothing", nil), 400, "unknown purpose list")
	status(t, w.call(w.desk, http.MethodGet, "/v1/portal/subjects/not-a-uuid/links", nil), 404, "bad subject")

	// The old intake route lists the same links in its own shape.
	rec = w.call(w.desk, http.MethodGet, "/v1/portal/clients/"+w.client+"/links", nil)
	status(t, rec, 200, "client links")
	if strings.Count(rec.Body.String(), `"form_id":"`+w.formID+`"`) != 2 {
		t.Fatalf("client links: %s", rec.Body.String())
	}
}

// TestGenericLinkRefusals: an unknown purpose, a bad body and a ref the
// purpose's CheckRef refuses are each a 400 with a code only.
func TestGenericLinkRefusals(t *testing.T) {
	w := newWorld(t)
	for name, body := range map[string]map[string]any{
		"unknown purpose":    {"purpose": "synth.nothing", "subject_id": w.client},
		"malformed purpose":  {"purpose": "intake", "subject_id": w.client, "ref_id": w.formID},
		"bad subject":        {"purpose": portal.PurposeIntake, "subject_id": "x", "ref_id": w.formID},
		"bad ref":            {"purpose": portal.PurposeIntake, "subject_id": w.client, "ref_id": "x"},
		"form not in clinic": {"purpose": portal.PurposeIntake, "subject_id": w.client, "ref_id": portalfixtures.NewID()},
		"no form":            {"purpose": portal.PurposeIntake, "subject_id": w.client},
		"lifetime too long":  {"purpose": portal.PurposeIntake, "subject_id": w.client, "ref_id": w.formID, "lifetime_days": 31},
	} {
		rec := w.call(w.admin, http.MethodPost, "/v1/portal/links", body)
		if rec.Code != 400 || rec.Body.String() != `{"error":"`+string(phiguard.ErrInvalid)+`"}`+"\n" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
}

// TestRevokeByPurposeOp: revoking goes by the link's purpose's Authorize.
func TestRevokeByPurposeOp(t *testing.T) {
	w := newWorld(t)
	_, out := w.makePurposeLink(w.desk, map[string]any{"purpose": portal.PurposeIntake, "subject_id": w.client, "ref_id": w.formID})
	id, _ := out["link_id"].(string)
	status(t, w.call(w.onTeam, http.MethodPost, "/v1/portal/links/"+id+"/revoke", nil), 403, "clinician revoke")
	status(t, w.call(w.admin, http.MethodPost, "/v1/portal/links/"+id+"/revoke", nil), 204, "admin revoke")
}

// TestLinksWhileListenerOff: with the public listener off, the staff routes
// still answer, but making a link answers 503 portal_off, on the generic
// route and on the window's.
func TestLinksWhileListenerOff(t *testing.T) {
	lis := &portalapi.Listener{}
	w := newWorldWith(t, func(_ *world, in *Inputs) { in.Listener = lis })
	off := `{"error":"` + portalapi.CodePortalOff + `"}` + "\n"
	rec := w.call(w.desk, http.MethodPost, "/v1/portal/links", map[string]any{"purpose": portal.PurposeIntake, "subject_id": w.client, "ref_id": w.formID})
	if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != off {
		t.Fatalf("generic make while off: %d %s", rec.Code, rec.Body.String())
	}
	rec = w.call(w.desk, http.MethodPost, "/v1/portal/clients/"+w.client+"/links", map[string]any{"form_id": w.formID})
	if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != off {
		t.Fatalf("intake make while off: %d %s", rec.Code, rec.Body.String())
	}
	status(t, w.call(w.desk, http.MethodGet, "/v1/portal/forms", nil), 200, "forms while off")
	status(t, w.call(w.desk, http.MethodGet, "/v1/portal/clients/"+w.client+"/links", nil), 200, "links while off")
	// A link made before the listener stopped (here, straight through the
	// service, which does not ask the listener) is listed with public_on
	// false, so the window can say it cannot open.
	if _, _, err := w.built.Service.MakeLink(context.Background(), w.desk, w.client, w.formID, 0); err != nil {
		t.Fatal(err)
	}
	rec = w.call(w.desk, http.MethodGet, "/v1/portal/clients/"+w.client+"/links", nil)
	if body := rec.Body.String(); !strings.Contains(body, `"state":"open"`) || !strings.Contains(body, `"public_on":false`) {
		t.Fatalf("links while off: %s", body)
	}
	lis.Start("https://127.0.0.1:8555/")
	code, out := w.makeLink(w.desk)
	if code != 201 || !strings.HasPrefix(out["url"].(string), "https://127.0.0.1:8555/portal/intake/") {
		t.Fatalf("make once on: %d %v", code, out)
	}
	rec = w.call(w.desk, http.MethodGet, "/v1/portal/clients/"+w.client+"/links", nil)
	if body := rec.Body.String(); strings.Contains(body, `"public_on":false`) || strings.Count(body, `"public_on":true`) != 2 {
		t.Fatalf("links once on: %s", body)
	}
	if links, _ := w.built.Service.LinksFor(context.Background(), w.desk, w.client, nil); len(links) != 2 {
		t.Fatal("link not stored")
	}
}

// TestBuildRegistersIntake: Build's registry holds intake and stays open
// for other modules until frozen.
func TestBuildRegistersIntake(t *testing.T) {
	w := newWorld(t)
	p, ok := w.built.Purposes.Lookup(portal.PurposeIntake)
	if !ok || p.Verify != portal.VerifyBirthDate || p.Shows != phiguard.P2 || p.Authorize == nil || p.CheckRef == nil {
		t.Fatal("intake purpose")
	}
	if w.built.Purposes.Frozen() {
		t.Fatal("frozen by Build")
	}
}

// synthRole is a role no core rule knows: only the test purpose's
// Authorize gives it anything.
const synthRole authz.Role = "synth_courier"

// registerCourier registers synth.courier, a P0 purpose with no verifier
// whose Authorize allows synthRole alone and whose page completes the link.
func registerCourier(t *testing.T, w *world) {
	t.Helper()
	err := w.built.Purposes.Register(portal.Purpose{
		Key: "synth.courier", Label: "SYNTH courier", Verify: portal.VerifyNone, Shows: phiguard.P0,
		Authorize: func(_ context.Context, a authz.Actor, subjectID, _ string) error {
			if a.Role != synthRole {
				return portal.ErrForbidden
			}
			return nil
		},
		CheckRef: func(context.Context, authz.Actor, string, string) error { return nil },
		Serve: func(rw http.ResponseWriter, r *http.Request, o portal.Opened) {
			if r.Method == http.MethodPost {
				if err := o.Complete(r.Context(), func(pgx.Tx) error { return nil }); err != nil {
					http.Error(rw, "SYNTH not done", http.StatusConflict)
					return
				}
				_, _ = rw.Write([]byte("SYNTH delivered"))
				return
			}
			_, _ = rw.Write([]byte("SYNTH courier page"))
		},
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestPurposeAuthorizeEndToEnd: a purpose whose Authorize allows only a
// made-up role: that role makes, lists and revokes its links over the
// staff API and a link opens and completes on the public pages; every core
// role, admin included, is refused with 403.
func TestPurposeAuthorizeEndToEnd(t *testing.T) {
	w := newWorld(t)
	registerCourier(t, w)
	w.built.Purposes.Freeze()
	courier := authz.Actor{TenantID: w.tenant, UserID: portalfixtures.NewID(), Role: synthRole, MFAVerified: true}
	body := map[string]any{"purpose": "synth.courier", "subject_id": w.client}

	for name, a := range map[string]authz.Actor{"admin": w.admin, "front desk": w.desk, "clinician": w.onTeam} {
		if code, _ := w.makePurposeLink(a, body); code != http.StatusForbidden {
			t.Errorf("%s makes a courier link: %d", name, code)
		}
	}
	noMFA := courier
	noMFA.MFAVerified = false
	if code, _ := w.makePurposeLink(noMFA, body); code != http.StatusForbidden {
		t.Fatalf("courier without MFA: %d", code)
	}
	code, out := w.makePurposeLink(courier, body)
	if code != http.StatusCreated {
		t.Fatalf("courier makes a link: %d", code)
	}
	listPath := "/v1/portal/subjects/" + w.client + "/links?purpose=synth.courier"
	status(t, w.call(courier, http.MethodGet, listPath, nil), 200, "courier lists")
	status(t, w.call(w.admin, http.MethodGet, listPath, nil), 403, "admin lists courier links")

	// The link opens on the public pages with no verifier and completes once.
	srv := httptest.NewTLSServer(w.built.Public)
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	c := *srv.Client()
	c.Jar = jar
	page := srv.URL + out["path"].(string)
	res, err := c.Get(page)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || string(got) != "SYNTH courier page" {
		t.Fatalf("courier page: %d", res.StatusCode)
	}
	u, _ := url.Parse(srv.URL + "/portal/")
	csrf := ""
	for _, ck := range jar.Cookies(u) {
		if ck.Name == "portal_csrf" {
			csrf = ck.Value
		}
	}
	res, err = c.PostForm(page, url.Values{"csrf": {csrf}})
	if err != nil {
		t.Fatal(err)
	}
	got, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || string(got) != "SYNTH delivered" {
		t.Fatalf("courier complete: %d", res.StatusCode)
	}

	// Revoke: the admin is refused, the courier may.
	_, out2 := w.makePurposeLink(courier, body)
	id, _ := out2["link_id"].(string)
	status(t, w.call(w.admin, http.MethodPost, "/v1/portal/links/"+id+"/revoke", nil), 403, "admin revokes a courier link")
	status(t, w.call(courier, http.MethodPost, "/v1/portal/links/"+id+"/revoke", nil), 204, "courier revokes")
	rec := w.call(courier, http.MethodGet, listPath, nil)
	if !strings.Contains(rec.Body.String(), `"state":"used"`) || !strings.Contains(rec.Body.String(), `"state":"revoked"`) {
		t.Fatalf("courier list: %s", rec.Body.String())
	}
}

// TestRefusingAuthorizeIs403: an Authorize that refuses everyone gives 403
// on make, list and revoke, and no link is made.
func TestRefusingAuthorizeIs403(t *testing.T) {
	w := newWorld(t)
	err := w.built.Purposes.Register(portal.Purpose{
		Key: "synth.never", Label: "SYNTH never", Verify: portal.VerifyNone, Shows: phiguard.P0,
		Authorize: func(context.Context, authz.Actor, string, string) error { return portal.ErrForbidden },
		CheckRef:  func(context.Context, authz.Actor, string, string) error { return nil },
		Serve:     func(http.ResponseWriter, *http.Request, portal.Opened) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := w.makePurposeLink(w.admin, map[string]any{"purpose": "synth.never", "subject_id": w.client}); code != http.StatusForbidden {
		t.Fatalf("make: %d", code)
	}
	status(t, w.call(w.admin, http.MethodGet, "/v1/portal/subjects/"+w.client+"/links?purpose=synth.never", nil), 403, "list")
	if links, _ := w.built.Service.LinksFor(context.Background(), w.admin, w.client, nil); len(links) != 0 {
		t.Fatal("a refused link was made")
	}
}
