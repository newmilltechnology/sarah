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
	f := SampleForm(tenant, now)
	if f.Name != SampleFormName || !strings.HasPrefix(f.Name, "SYNTH") || !f.Synthetic {
		t.Fatal("form not synthetic")
	}
	clean, err := portal.CheckForm(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, fd := range clean.Fields {
		if !strings.HasPrefix(fd.Label, "SYNTH") {
			t.Fatalf("label of %s not SYNTH", fd.Key)
		}
		for _, o := range fd.Options {
			if !strings.HasPrefix(o, "SYNTH") {
				t.Fatalf("option of %s not SYNTH", fd.Key)
			}
		}
	}
	if _, err := clean.Validate(SampleAnswers()); err != nil {
		t.Fatalf("sample answers fail: %v", err)
	}
	for k, v := range SampleAnswers() {
		if (k == "preferred_name" || k == "reason_for_visit" || k == "contact_time") && !strings.HasPrefix(v, "SYNTH") {
			t.Fatalf("answer %s not SYNTH", k)
		}
	}
	l, tok := Link(tenant, NewID(), f.ID, NewID(), now, time.Hour)
	if _, err := portal.CheckLink(l); err != nil || tok == "" || !l.Synthetic {
		t.Fatal("link")
	}
	b := BookingRequest(tenant, NewID(), NewID(), now, now)
	if _, err := portal.CheckBookingRequest(b); err != nil || !b.Synthetic ||
		!strings.HasPrefix(b.RequesterName, "SYNTH") || !strings.HasPrefix(b.RequesterContact, "SYNTH") {
		t.Fatal("booking request")
	}
}
