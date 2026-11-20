package uploadhttp

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"newmill-platform/internal/uploads"
)

func TestWriteErrorCodesOnly(t *testing.T) {
	cases := map[error]int{
		uploads.ErrTooLarge: http.StatusRequestEntityTooLarge, uploads.ErrType: http.StatusUnsupportedMediaType,
		uploads.ErrOrder: http.StatusConflict, uploads.ErrNotFound: http.StatusNotFound,
		uploads.ErrForbidden: http.StatusForbidden, uploads.ErrMismatch: http.StatusBadRequest,
		errors.New("SYNTH secret detail"): http.StatusInternalServerError,
	}
	for err, want := range cases {
		w := httptest.NewRecorder()
		WriteError(w, err)
		if w.Code != want || strings.Contains(w.Body.String(), "SYNTH") {
			t.Errorf("%v: %d %s", err, w.Code, w.Body.String())
		}
	}
	if got := len(Routes(nil, "/v1/uploads")); got != 4 {
		t.Errorf("%d routes", got)
	}
}
