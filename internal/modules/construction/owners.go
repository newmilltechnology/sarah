package construction

import (
	"context"

	"newmill-platform/internal/authz"
)

// The documents owner types this module registers. Forms reads the same
// registry, so incident reports, sign-offs and checklists file on these
// owners too.
const (
	OwnerSite  = "construction.site"  // orientation sign-offs, monthly checks
	OwnerLog   = "construction.log"   // photos on a site log
	OwnerCheck = "construction.check" // incident reports, hazard photos
)

// MayWriteCheck lets the crew file an incident report or photo on a check:
// each person involved files one.
func (s *Service) MayWriteCheck(ctx context.Context, a authz.Actor, id string) error {
	return s.MayReadCheck(ctx, a, id)
}
