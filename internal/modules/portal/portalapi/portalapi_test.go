package portalapi

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalfixtures"
)

func TestErrorsCarryCodesOnly(t *testing.T) {
	cases := map[error]int{
		portal.ErrForbidden:               http.StatusForbidden,
		portal.ErrMissing:                 http.StatusNotFound,
		portal.ErrBadRequest:              http.StatusBadRequest,
		portal.ErrInternal:                http.StatusInternalServerError,
		portal.ErrConflict:                http.StatusConflict,
		errors.New("SYNTH secret detail"): http.StatusInternalServerError,
	}
	for err, want := range cases {
		rec := httptest.NewRecorder()
		writeServiceError(rec, err)
		if rec.Code != want || strings.Contains(rec.Body.String(), "SYNTH") || !strings.HasPrefix(rec.Body.String(), `{"error":"`) {
			t.Errorf("%v: %d %s", err, rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Error("error cacheable")
		}
	}
}

func TestIntakePathAndRoutes(t *testing.T) {
	tenant := portalfixtures.NewID()
	tok, _, _ := portal.NewToken()
	p := IntakePath(tenant, tok)
	gt, gk, ok := portal.ParseLinkRef(strings.TrimPrefix(p, "/portal/intake/"))
	if !ok || gt != tenant || gk != tok {
		t.Fatal("intake path does not parse back")
	}
	seen := map[string]bool{}
	for _, r := range Routes(nil, Config{}) {
		if seen[r.Pattern] || r.Handler == nil || !strings.Contains(r.Pattern, " /v1/portal/") {
			t.Fatalf("route %q", r.Pattern)
		}
		seen[r.Pattern] = true
	}
}
