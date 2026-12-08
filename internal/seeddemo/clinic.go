//go:build !assembly || a_clinic

package seeddemo

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	clinicassembly "newmill-platform/internal/assembly/clinic"
	"newmill-platform/internal/authz"
)

// The synthetic clinic: the clinic build's seed (the care seed, care.go).

// seedClinic makes the synthetic clinic: an admin, a front desk and a
// clinician, clients, a care team, a week of appointments, three session
// notes and the portal's sample intake form.
func seedClinic(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, loc *time.Location, now time.Time, hipaa bool) (string, []staff, error) {
	c, err := seedCare(ctx, pool, fieldKey, loc, now, hipaa, care{business: "SYNTH Clinic",
		seats: [3]seat{{authz.RoleAdmin, "SYNTH Admin"}, {authz.RoleFrontDesk, "SYNTH Front Desk"}, {authz.RoleClinician, "SYNTH Clinician"}},
		visit: "SYNTH Session", first: "SYNTH Intake", mods: clinicassembly.Modules()})
	if err != nil {
		return "", nil, err
	}
	// The chain must verify after all of it.
	chainOK, err := verifyChain(ctx, pool, c.id)
	if err != nil || !chainOK {
		return "", nil, errors.New("audit chain check")
	}
	return c.id, c.people, nil
}

// Clinic makes one synthetic clinic over pool (all migrations already
// applied) and returns its id and the text of its three logins. The text
// holds passwords and TOTP secrets: write it only to a file the caller
// creates, never to a log.
func Clinic(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, loc *time.Location, now time.Time) (string, string, error) {
	return ClinicWith(ctx, pool, fieldKey, loc, now, true)
}

// ClinicWith is Clinic with the clinic's HIPAA flag chosen: a clinic build
// is covered; the core demo the installer makes is not, so every setting can
// be tried (Nicky, 2026-11-20).
func ClinicWith(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, loc *time.Location, now time.Time, hipaa bool) (string, string, error) {
	id, people, err := seedClinic(ctx, pool, fieldKey, loc, now, hipaa)
	if err != nil {
		return "", "", err
	}
	return id, credentialsText("clinic", id, people), nil
}
