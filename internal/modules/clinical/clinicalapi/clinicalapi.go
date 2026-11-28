// Package clinicalapi is the published boundary of the clinical layer: what
// other modules may ask it, by name through module.Context. It holds no
// database and no logic.
package clinicalapi

import (
	"context"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/claims/x837"
)

// The names the clinical layer publishes these under.
const (
	// ServiceCareTeamCheck is a CareTeam.
	ServiceCareTeamCheck = "clinical.oncareteam"
	// ServiceClaimPatients is a ClaimPatients.
	ServiceClaimPatients = "clinical.claimpatients"
	// ServiceProfiles is the clinical profile service (*profiles.Service).
	ServiceProfiles = "clinical.profiles"
)

// CareTeam answers care-team membership, moved here from custapi.Reader:
// a build without the clinical layer has no care team.
type CareTeam interface {
	// IsOnCareTeam reports whether clinicianID is on the care team of
	// customerID. It first runs the customers module's own check for the
	// actor on customerID, so an actor who may not see the customer cannot
	// probe the team: that is custapi.ErrNotFound.
	IsOnCareTeam(ctx context.Context, tenantID string, actor authz.Actor, clinicianID, customerID string) (bool, error)
}

// ClaimPatients builds a customer as an 837 person, from the customers
// module's details and the clinical profile's insurer sex.
type ClaimPatients interface {
	ClaimPatient(ctx context.Context, tenantID, customerID string) (x837.Person, error)
}
