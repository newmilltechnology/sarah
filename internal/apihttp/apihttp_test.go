package apihttp

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"newmill-platform/internal/phiguard"
)

func TestDecodeJSON(t *testing.T) {
	var v struct{ A string }
	req := func(ct, body string) (*httptest.ResponseRecorder, *http.Request) {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		r.Header.Set("Content-Type", ct)
		return httptest.NewRecorder(), r
	}
	w, r := req("application/json", `{"A":"SYNTH"}`)
	if !DecodeJSON(w, r, &v, DefaultBodyBytes) || v.A != "SYNTH" {
		t.Fatal("good body refused")
	}
	for name, c := range map[string][2]string{
		"type":     {"text/plain", `{"A":"x"}`},
		"unknown":  {"application/json", `{"B":"x"}`},
		"trailing": {"application/json", `{"A":"x"} {}`},
		"too long": {"application/json", `{"A":"` + strings.Repeat("x", 5000) + `"}`},
	} {
		w, r := req(c[0], c[1])
		if DecodeJSON(w, r, &v, DefaultBodyBytes) {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestErrorsCarryACodeOnly(t *testing.T) {
	w := httptest.NewRecorder()
	WriteServiceError(w, &phiguard.ClientError{Code: phiguard.ErrNotFound})
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), `"not_found"`) {
		t.Errorf("not found = %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	WriteServiceError(w, errors.New("SYNTH detail"))
	if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "SYNTH") {
		t.Errorf("internal = %d %s", w.Code, w.Body.String())
	}
	r := httptest.NewRequest(http.MethodGet, "/x", nil)
	r.SetPathValue("id", "not-a-uuid")
	w = httptest.NewRecorder()
	if _, ok := PathID(w, r); ok || w.Code != http.StatusNotFound {
		t.Error("a bad id passed")
	}
}
