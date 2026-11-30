// Package portalfixtures builds synthetic portal records for tests: one
// links of a synthetic purpose and booking requests. Every name and value starts
// with SYNTH and every record carries Synthetic = true. Nothing here is real.
package portalfixtures

import (
	"context"
	"net/http"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/phiguard"
)

// NewID returns a fresh uuid; it panics only if crypto/rand fails.
func NewID() string {
	id, err := ids.NewUUID()
	if err != nil {
		panic("portalfixtures: no randomness")
	}
	return id
}

// SynthPurpose is the purpose of the fixtures' links: tests register it
// (SynthPurposeDef) as a module would register its own.
const SynthPurpose = "portal.synth"

// Link returns a synthetic link of SynthPurpose for clientID about refID, made by
// createdBy at at, open for lifetime, and its token. Only the hash is in the link.
func Link(tenantID, clientID, refID, createdBy string, at time.Time, lifetime time.Duration) (portal.Link, string) {
	token, hash, err := portal.NewToken()
	if err != nil {
		panic("portalfixtures: no randomness")
	}
	return portal.Link{
		ID: NewID(), TenantID: tenantID, SubjectID: clientID, RefID: refID, Purpose: SynthPurpose, Verify: portal.VerifyBirthDate, TokenHash: hash,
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

// SynthPurposeDef is SynthPurpose as a module would register it: checked
// by date of birth, showing P2, its links made under authorize and checkRef
// (nil allows). Its page answers 200 "SYNTH page" on an open link.
func SynthPurposeDef(authorize, checkRef func(ctx context.Context, a authz.Actor, subjectID, refID string) error) portal.Purpose {
	allow := func(context.Context, authz.Actor, string, string) error { return nil }
	if authorize == nil {
		authorize = allow
	}
	if checkRef == nil {
		checkRef = allow
	}
	return portal.Purpose{
		Key: SynthPurpose, Label: "SYNTH purpose", Verify: portal.VerifyBirthDate, Shows: phiguard.P2,
		Authorize: authorize, CheckRef: checkRef,
		Serve: func(w http.ResponseWriter, r *http.Request, o portal.Opened) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("SYNTH page"))
		},
	}
}
