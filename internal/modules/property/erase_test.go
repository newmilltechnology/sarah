package property

import "testing"

// An erased resident or document must hold the tombstone, nothing else.
func TestEraseTombstones(t *testing.T) {
	r := Resident{ID: synthTenant, TenantID: synthTenant, FirstName: "SYNTH Ada", LastName: "Example", Email: "synth-ada@example.com",
		Phone: "+12025550101", EmailOK: true, SMSOK: true, Synthetic: true, CreatedAt: synthNow}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	e := r.Erase(synthNow)
	if err := e.Validate(); err != nil || e.FirstName != ErasedFirstName || e.Email != "" || e.Phone != "" || e.EmailOK || e.SMSOK || !e.Archived {
		t.Fatalf("erased %+v %v", e, err)
	}
	left := e
	left.Email = "synth-ada@example.com"
	if left.Validate() == nil {
		t.Error("an erased resident kept an email")
	}
	half := r
	half.ErasedAt = e.ErasedAt
	if half.Validate() == nil {
		t.Error("erased_at set on a named resident")
	}

	d := Document{ID: synthTenant, TenantID: synthTenant, OwnerType: OwnerResident, OwnerID: synthTenant, Title: "SYNTH Ada ID", Kind: LeaseDoc,
		ContentType: "text/plain", Size: 4, SHA256: "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08", Synthetic: true, CreatedAt: synthNow}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	ed := d.Erase(synthNow)
	if err := ed.Validate(); err != nil || ed.Title != ErasedTitle || ed.SHA256 != "" {
		t.Fatalf("erased document %+v %v", ed, err)
	}
	ed.Title = d.Title
	if ed.Validate() == nil {
		t.Error("an erased document kept its title")
	}
}
