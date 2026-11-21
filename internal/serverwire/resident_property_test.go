package serverwire

import "testing"

// Without a database the resident portal stays off, and pages need a
// resident layer to join.
func TestResidentWiringNeedsParts(t *testing.T) {
	if ResidentDirectory(nil, nil) != nil {
		t.Error("a directory without a database")
	}
	if ResidentPages(nil, nil, nil) == nil {
		t.Error("pages without a resident layer")
	}
}
