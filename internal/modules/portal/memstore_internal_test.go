package portal

import (
	"bytes"
	"context"
	"testing"
	"time"
)

// The memory store holds requesters only sealed.
func TestMemoryStoreHoldsOnlySealed(t *testing.T) {
	ctx := context.Background()
	key := bytes.Repeat([]byte{7}, 32)
	m, err := NewMemoryStore(key)
	if err != nil {
		t.Fatal(err)
	}
	tenant := "6f1f7a3e-1c2b-4d5e-8f90-0a1b2c3d4e5f"
	staff := "8f1f7a3e-1c2b-4d5e-8f90-0a1b2c3d4e5f"
	now := time.Now()
	b := BookingRequest{ID: "cf1f7a3e-1c2b-4d5e-8f90-0a1b2c3d4e5f", TenantID: tenant, StaffID: staff,
		AppointmentTypeID: "9f1f7a3e-1c2b-4d5e-8f90-0a1b2c3d4e5f", Start: now, End: now.Add(time.Hour), RequesterName: "SYNTH-plain-name",
		RequesterContact: "SYNTH-plain-contact", Status: StatusPending, CreatedAt: now, Synthetic: true}
	if err := m.InsertBookingRequest(ctx, b); err != nil {
		t.Fatal(err)
	}
	for _, mb := range m.bookings {
		if mb.b.RequesterName != "" || mb.b.RequesterContact != "" ||
			bytes.Contains(mb.sealedName, []byte("SYNTH-plain")) || bytes.Contains(mb.sealedCont, []byte("SYNTH-plain")) {
			t.Fatal("requester held in the clear")
		}
	}
}
