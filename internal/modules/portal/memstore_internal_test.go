package portal

import (
	"bytes"
	"context"
	"testing"
	"time"
)

// The memory store holds answers and requesters only sealed.
func TestMemoryStoreHoldsOnlySealed(t *testing.T) {
	ctx := context.Background()
	key := bytes.Repeat([]byte{7}, 32)
	m, err := NewMemoryStore(key)
	if err != nil {
		t.Fatal(err)
	}
	tenant := "6f1f7a3e-1c2b-4d5e-8f90-0a1b2c3d4e5f"
	client := "7f1f7a3e-1c2b-4d5e-8f90-0a1b2c3d4e5f"
	staff := "8f1f7a3e-1c2b-4d5e-8f90-0a1b2c3d4e5f"
	now := time.Now()
	f := Form{ID: "9f1f7a3e-1c2b-4d5e-8f90-0a1b2c3d4e5f", TenantID: tenant, Name: "SYNTH f", Version: 1, CreatedAt: now,
		Fields: []FormField{{Key: "q", Label: "SYNTH q", Kind: KindText, Required: true}}, Synthetic: true}
	if err := m.InsertForm(ctx, f); err != nil {
		t.Fatal(err)
	}
	_, hash, _ := NewToken()
	l := Link{ID: "af1f7a3e-1c2b-4d5e-8f90-0a1b2c3d4e5f", TenantID: tenant, SubjectID: client, RefID: f.ID, Purpose: PurposeIntake, Verify: VerifyBirthDate,
		TokenHash: hash, CreatedBy: staff, CreatedAt: now, ExpiresAt: now.Add(time.Hour), Synthetic: true}
	if err := m.InsertLink(ctx, l); err != nil {
		t.Fatal(err)
	}
	s := Submission{ID: "bf1f7a3e-1c2b-4d5e-8f90-0a1b2c3d4e5f", TenantID: tenant, LinkID: l.ID, ClientID: client, FormID: f.ID,
		FormVersion: 1, Answers: Answers{"q": "SYNTH-plain-answer"}, SubmittedAt: now, Synthetic: true}
	if err := m.Submit(ctx, s); err != nil {
		t.Fatal(err)
	}
	b := BookingRequest{ID: "cf1f7a3e-1c2b-4d5e-8f90-0a1b2c3d4e5f", TenantID: tenant, StaffID: staff,
		AppointmentTypeID: f.ID, Start: now, End: now.Add(time.Hour), RequesterName: "SYNTH-plain-name",
		RequesterContact: "SYNTH-plain-contact", Status: StatusPending, CreatedAt: now, Synthetic: true}
	if err := m.InsertBookingRequest(ctx, b); err != nil {
		t.Fatal(err)
	}
	for _, ms := range m.submissions {
		if ms.s.Answers != nil || bytes.Contains(ms.sealed, []byte("SYNTH-plain")) {
			t.Fatal("submission held in the clear")
		}
	}
	for _, mb := range m.bookings {
		if mb.b.RequesterName != "" || mb.b.RequesterContact != "" ||
			bytes.Contains(mb.sealedName, []byte("SYNTH-plain")) || bytes.Contains(mb.sealedCont, []byte("SYNTH-plain")) {
			t.Fatal("requester held in the clear")
		}
	}
}
