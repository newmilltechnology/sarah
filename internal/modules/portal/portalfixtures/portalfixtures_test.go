package portalfixtures

import (
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/modules/portal"
)

func TestFixturesAreSyntheticAndValid(t *testing.T) {
	now := time.Now()
	tenant := NewID()
	l, tok := Link(tenant, NewID(), NewID(), NewID(), now, time.Hour)
	if _, err := portal.CheckLink(l); err != nil || tok == "" || !l.Synthetic || l.Purpose != SynthPurpose {
		t.Fatal("link")
	}
	if p := SynthPurposeDef(nil, nil); portal.NewPurposes().Register(p) != nil {
		t.Fatal("the synthetic purpose does not register")
	}
	b := BookingRequest(tenant, NewID(), NewID(), now, now)
	if _, err := portal.CheckBookingRequest(b); err != nil || !b.Synthetic ||
		!strings.HasPrefix(b.RequesterName, "SYNTH") || !strings.HasPrefix(b.RequesterContact, "SYNTH") {
		t.Fatal("booking request")
	}
}
