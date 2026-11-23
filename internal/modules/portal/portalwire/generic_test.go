package portalwire

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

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
// intake route always was (the purpose's MakeOp: admin and front desk, the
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

// TestRevokeByPurposeOp: revoking goes by the link's purpose's MakeOp.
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
	lis.Start("https://127.0.0.1:8555/")
	code, out := w.makeLink(w.desk)
	if code != 201 || !strings.HasPrefix(out["url"].(string), "https://127.0.0.1:8555/portal/intake/") {
		t.Fatalf("make once on: %d %v", code, out)
	}
	if links, _ := w.built.Service.LinksFor(context.Background(), w.desk, w.client, "", portal.OpRevokeLink); len(links) != 1 {
		t.Fatal("link not stored")
	}
}

// TestBuildRegistersIntake: Build's registry holds intake and stays open
// for other modules until frozen.
func TestBuildRegistersIntake(t *testing.T) {
	w := newWorld(t)
	p, ok := w.built.Purposes.Lookup(portal.PurposeIntake)
	if !ok || p.Verify != portal.VerifyBirthDate || p.Shows != phiguard.P2 || p.MakeOp != portal.OpMakeLink {
		t.Fatal("intake purpose")
	}
	if w.built.Purposes.Frozen() {
		t.Fatal("frozen by Build")
	}
}
