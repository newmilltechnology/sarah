package suitewords

import (
	"testing"

	"newmill-platform/internal/build"
)

func TestFor(t *testing.T) {
	w, ok := For(build.Fitness)
	if !ok || w.Customer.One != "member" || w.Schedule.Customer != "Member" || w.Schedule.CustomerPlural != "Members" || w.Schedule.Appointment != "Session" {
		t.Fatalf("fitness words %+v", w)
	}
	for _, p := range []build.Profile{build.Clinic, build.Property, build.Neutral, build.Construction, build.Allied, build.MedSpa, build.HomeCare, build.Vet} {
		if _, ok := For(p); ok {
			t.Errorf("%s has suite words; its words come from its own layer", p)
		}
	}
	for p, w := range byBuild {
		c, s := w.Customer, w.Schedule
		if c.One == "" || c.Many == "" || c.Former == "" || c.InactiveLabel == "" || s.Staff == "" || s.StaffPlural == "" ||
			s.Customer == "" || s.CustomerPlural == "" || s.BookableType == "" || s.Appointment == "" {
			t.Errorf("%s: a word is missing: %+v", p, w)
		}
	}
}
