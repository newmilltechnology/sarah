package clinicalapi

import (
	"strings"
	"testing"
)

// The published names are distinct and the clinical layer's own.
func TestServiceNames(t *testing.T) {
	seen := map[string]bool{}
	for _, n := range []string{ServiceCareTeamCheck, ServiceClaimPatients, ServiceProfiles} {
		if seen[n] || !strings.HasPrefix(n, "clinical.") || n == "clinical.careteam" {
			t.Errorf("name %q", n)
		}
		seen[n] = true
	}
}
