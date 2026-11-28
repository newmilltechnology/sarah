// Package portalfixtures builds synthetic portal records for tests: one
// sample intake form, links and booking requests. Every name and value starts
// with SYNTH and every record carries Synthetic = true. Nothing here is real.
package portalfixtures

import (
	"context"
	"time"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/phiguard"
)

// SampleFormName is the name of the sample intake form.
const SampleFormName = "SYNTH Sample intake"

// NewID returns a fresh uuid; it panics only if crypto/rand fails.
func NewID() string {
	id, err := ids.NewUUID()
	if err != nil {
		panic("portalfixtures: no randomness")
	}
	return id
}

// SampleForm returns version 1 of the synthetic sample intake form for
// tenantID, made at at.
// Clinical layer (plan v2): intake, moves there; wording left as is.
func SampleForm(tenantID string, at time.Time) portal.Form {
	return portal.Form{
		ID: NewID(), TenantID: tenantID, Name: SampleFormName, Version: 1, CreatedAt: at, Synthetic: true,
		Fields: []portal.FormField{
			{Key: "preferred_name", Label: "SYNTH What should we call you?", Kind: portal.KindText, Class: phiguard.P1},
			{Key: "reason_for_visit", Label: "SYNTH What brings you in?", Kind: portal.KindLongText, Required: true},
			{Key: "prior_therapy", Label: "SYNTH Have you seen a therapist before?", Kind: portal.KindYesNo, Required: true},
			{Key: "last_seen", Label: "SYNTH When did you last see one?", Kind: portal.KindDate},
			{Key: "contact_time", Label: "SYNTH Best time to reach you", Kind: portal.KindChoice,
				Options: []string{"SYNTH Morning", "SYNTH Afternoon", "SYNTH Evening"}, Class: phiguard.P1},
		},
	}
}

// SampleAnswers returns synthetic answers that pass SampleForm.
func SampleAnswers() portal.Answers {
	return portal.Answers{
		"preferred_name":   "SYNTH Sam",
		"reason_for_visit": "SYNTH reason for visit, line one.\nSYNTH line two.",
		"prior_therapy":    portal.Yes,
		"last_seen":        "2024-03-15",
		"contact_time":     "SYNTH Evening",
	}
}

// Link returns a synthetic intake link for clientID to formID, made by
// createdBy at at, open for lifetime, and its token. Only the hash is in the link.
// Clinical layer (plan v2): intake, moves there; wording left as is.
func Link(tenantID, clientID, formID, createdBy string, at time.Time, lifetime time.Duration) (portal.Link, string) {
	token, hash, err := portal.NewToken()
	if err != nil {
		panic("portalfixtures: no randomness")
	}
	return portal.Link{
		ID: NewID(), TenantID: tenantID, SubjectID: clientID, RefID: formID, Purpose: portal.PurposeIntake, Verify: portal.VerifyBirthDate, TokenHash: hash,
		CreatedBy: createdBy, CreatedAt: at, ExpiresAt: at.Add(lifetime), Synthetic: true,
	}, token
}

// BookingRequest returns a pending synthetic request for staffID and
// typeID, an hour from start, made at at.
func BookingRequest(tenantID, staffID, typeID string, start, at time.Time) portal.BookingRequest {
	return portal.BookingRequest{
		ID: NewID(), TenantID: tenantID, StaffID: staffID, AppointmentTypeID: typeID,
		Start: start, End: start.Add(time.Hour),
		RequesterName: "SYNTH Requester", RequesterContact: "SYNTH-requester@example.invalid",
		Status: portal.StatusPending, CreatedAt: at, Synthetic: true,
	}
}

// BirthDates is a portal.BirthDates over a map from client id to date, for
// tests.
// Clinical layer (plan v2): intake, moves there; wording left as is.
type BirthDates map[string]time.Time

// VerifyBirthDate implements portal.BirthDates, comparing year, month and
// day. An unknown client, or a zero date on file, is portal.ErrNoBirthDate.
func (b BirthDates) VerifyBirthDate(_ context.Context, _ string, clientID string, given time.Time) (bool, error) {
	onFile := b[clientID]
	if onFile.IsZero() {
		return false, portal.ErrNoBirthDate
	}
	gy, gm, gd := given.Date()
	oy, om, od := onFile.Date()
	return !given.IsZero() && gy == oy && gm == om && gd == od, nil
}
