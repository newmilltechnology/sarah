package clinicwire

import (
	"testing"
)

// The clinic data services build over a nil pool: the stores are lazy,
// so no connection is opened, and every service and route is there.
func TestDataDepsNoPool(t *testing.T) {
	data, relay, err := DataDeps(nil, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if relay == nil {
		t.Fatal("no relay")
	}
	if data.Clients == nil || data.Notes == nil || data.CareTeam == nil ||
		data.Schedule == nil || data.ApptTypes == nil {
		t.Fatalf("incomplete build: %+v", data)
	}
	if len(data.Modules) == 0 {
		t.Fatal("no routes mounted")
	}
}
