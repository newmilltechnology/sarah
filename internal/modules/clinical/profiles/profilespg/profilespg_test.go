package profilespg

import (
	"context"
	"testing"

	"newmill-platform/internal/modules/clinical/profiles"
)

// No database is needed for these: a nil pool is refused, and a bad
// profile is refused before the pool is touched. The table itself is
// exercised against PostgreSQL by the acceptance walk.
func TestRefusesBeforeTheDatabase(t *testing.T) {
	if _, err := New(nil); err == nil {
		t.Fatal("New(nil) accepted")
	}
	s := &Store{}
	for _, p := range []profiles.Profile{
		{TenantID: "4b4b4b4b-0000-4000-8000-000000000001", CustomerRef: "4b4b4b4b-0000-4000-8000-0000000000d1", InsurerSex: "M"},
		{TenantID: "4b4b4b4b-0000-4000-8000-000000000001", CustomerRef: "4b4b4b4b-0000-4000-8000-0000000000d1", InsurerSex: "X", Synthetic: true},
		{TenantID: "SYNTH", CustomerRef: "4b4b4b4b-0000-4000-8000-0000000000d1", InsurerSex: "F", Synthetic: true},
	} {
		if err := s.Upsert(context.Background(), p); err != profiles.ErrInvalid {
			t.Errorf("Upsert(%+v) = %v, want ErrInvalid", p, err)
		}
	}
	if _, ok, err := s.Get(context.Background(), "SYNTH", "SYNTH"); ok || err != nil {
		t.Errorf("Get(bad ids) = %v, %v", ok, err)
	}
}
