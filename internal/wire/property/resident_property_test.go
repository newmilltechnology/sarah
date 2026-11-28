package property

import "testing"

// Without a database the resident portal stays off, and pages need a
// resident layer to join.
func TestResidentWiringNeedsParts(t *testing.T) {
	if ResidentDirectory(nil, nil, nil) != nil {
		t.Error("a directory without a database")
	}
	if ResidentPages(nil, nil, nil, nil) == nil {
		t.Error("pages without a resident layer")
	}
	if p, err := Resident(nil, nil, "SYNTH-clinic", t.TempDir(), nil); p != nil || err != nil {
		t.Errorf("a resident portal without a directory: %v %v", p, err)
	}
}
