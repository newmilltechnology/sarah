package schedhttp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/scheduling/schedapi"

	"newmill-platform/internal/modules/scheduling/schedsvc"
)

// The full walk over HTTP is internal/server's data test and the
// acceptance walk; this checks the routes follow the services.
func TestRoutesFollowServices(t *testing.T) {
	if got := Routes(Deps{}); len(got) != 0 {
		t.Fatalf("no services, %d routes", len(got))
	}
	if got := Routes(Deps{Schedule: &schedsvc.Service{}}); len(got) != 5 {
		t.Fatalf("%d routes", len(got))
	}
}

// The words route answers the layer's words, neutral by default.
func TestWordsRoute(t *testing.T) {
	layer := schedapi.NewLayer()
	routes := Routes(Deps{Words: layer.Words})
	if len(routes) != 1 || routes[0].Pattern != "GET /v1/scheduling/words" {
		t.Fatalf("routes %v", routes)
	}
	rec := httptest.NewRecorder()
	routes[0].Handler(rec, httptest.NewRequest(http.MethodGet, "/v1/scheduling/words", nil), authz.Actor{})
	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || got["staff"] != "Staff member" || got["bookable_type"] != "Booking type" {
		t.Fatalf("words = %d %v %v", rec.Code, got, err)
	}
}
