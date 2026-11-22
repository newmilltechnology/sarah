package clienthttp

import (
	"testing"

	"newmill-platform/internal/careteam"
	"newmill-platform/internal/modules/clientrecord/clientsvc"
	"newmill-platform/internal/modules/clientrecord/notes"
)

// Each group of routes is there only when its service is; the full walk
// over HTTP is internal/server's data test and the acceptance walk.
func TestRoutesFollowServices(t *testing.T) {
	if got := Routes(Deps{}); len(got) != 0 {
		t.Fatalf("no services, %d routes", len(got))
	}
	got := Routes(Deps{Clients: &clientsvc.Service{}, Notes: &notes.Service{}, CareTeam: &careteam.Service{}})
	if len(got) != 11 {
		t.Fatalf("%d routes", len(got))
	}
	for _, r := range got {
		if r.Handler == nil || (r.MaxBody != 0 && r.Pattern != "POST /v1/clients/{id}/notes") {
			t.Errorf("route %q", r.Pattern)
		}
	}
}
