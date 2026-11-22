package schedhttp

import (
	"testing"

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
