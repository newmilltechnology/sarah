//go:build !assembly || m_scheduling

package main

import (
	"context"
	"errors"
	"testing"

	"newmill-platform/client/coreclient"
)

type wordsFake struct {
	*fakeAPI
	words map[string]string
	err   error
}

func (w wordsFake) ScheduleWords(context.Context) (map[string]string, error) { return w.words, w.err }

// The schedule takes the server's words, keeps the neutral ones for any it
// does not give, and falls back to them when the call fails.
func TestScheduleWords(t *testing.T) {
	h := &liveHandler{api: wordsFake{fakeAPI: &fakeAPI{}, words: map[string]string{"staff": "Clinician", "SYNTH": "x"}}}
	got := h.scheduleWords(context.Background())
	if got["staff"] != "Clinician" || got["customer"] != "Customer" || got["SYNTH"] != "" {
		t.Fatalf("words = %v", got)
	}
	h = &liveHandler{api: wordsFake{fakeAPI: &fakeAPI{}, err: errors.New("SYNTH down")}}
	if got := h.scheduleWords(context.Background()); got["staff"] != "Staff member" {
		t.Fatalf("fallback words = %v", got)
	}
}

// Who can be booked: the clinicians in a clinic build, everyone elsewhere.
func TestBookableStaff(t *testing.T) {
	clin, desk := coreclient.Staff{Role: "clinician"}, coreclient.Staff{Role: "front_desk"}
	if !bookable(coreclient.Me{Build: "clinic"}, clin) || bookable(coreclient.Me{Build: "clinic"}, desk) {
		t.Fatal("clinic build")
	}
	if !bookable(coreclient.Me{Build: "neutral"}, desk) || !bookable(coreclient.Me{Build: "property"}, desk) {
		t.Fatal("neutral and property builds")
	}
}
