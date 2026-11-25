package clinicalhttp

import (
	"testing"

	"newmill-platform/internal/careteam"
	"newmill-platform/internal/modules/clinical/notes"
)

// Each group of routes is there only when its service is; the full walk
// over HTTP is internal/server's data test and the acceptance walk.
func TestRoutesFollowServices(t *testing.T) {
	if got := Routes(Deps{}); len(got) != 0 {
		t.Fatalf("no services, %d routes", len(got))
	}
	if got := Routes(Deps{Notes: &notes.Service{}}); len(got) != 2 {
		t.Fatalf("notes only, %d routes", len(got))
	}
	if got := Routes(Deps{CareTeam: &careteam.Service{}}); len(got) != 4 {
		t.Fatalf("care team only, %d routes", len(got))
	}
	got := Routes(Deps{Notes: &notes.Service{}, CareTeam: &careteam.Service{}})
	if len(got) != 6 {
		t.Fatalf("%d routes", len(got))
	}
	for _, r := range got {
		if r.Handler == nil || (r.MaxBody != 0 && r.Pattern != "POST /v1/customers/{id}/notes") {
			t.Errorf("route %q", r.Pattern)
		}
	}
	if got[1].MaxBody != noteBodyBytes {
		t.Errorf("note write MaxBody = %d", got[1].MaxBody)
	}
}
