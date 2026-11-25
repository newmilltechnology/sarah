package custhttp

import (
	"strings"
	"testing"

	"newmill-platform/internal/modules/customers/custsvc"
)

// The routes are there only when the service is; the full walk over HTTP is
// internal/server's data test and the acceptance walk.
func TestRoutesFollowServices(t *testing.T) {
	if got := Routes(Deps{}); len(got) != 0 {
		t.Fatalf("no services, %d routes", len(got))
	}
	got := Routes(Deps{Customers: &custsvc.Service{}})
	if len(got) != 5 {
		t.Fatalf("%d routes", len(got))
	}
	for _, r := range got {
		if r.Handler == nil || r.MaxBody != 0 || !strings.Contains(r.Pattern, " /v1/customers") {
			t.Errorf("route %q", r.Pattern)
		}
	}
}
