package server

import (
	"context"

	"newmill-platform/internal/switches"
)

// locked reports whether this install has locked the named switch.
func (s *server) locked(name string) bool {
	for _, l := range s.deps.LockedSettings {
		if l == "all" || l == name {
			return true
		}
	}
	return false
}

// lockedList is the locked switches, by name, for the Settings page.
func (s *server) lockedList() []string {
	out := []string{}
	for _, name := range switches.SwitchNames() {
		if s.locked(name) {
			out = append(out, name)
		}
	}
	return out
}

// mfaLowered reports whether the clinic has turned the second sign-in step
// off (its mfa switch lowered). A clinic marked HIPAA-covered can never
// lower it (switches.Change refuses), so this is only ever true for a clinic
// that is not.
func (s *server) mfaLowered(ctx context.Context, tenantID string) bool {
	if s.deps.Tenants == nil {
		return false
	}
	t, err := s.deps.Tenants.Get(ctx, tenantID)
	return err == nil && !t.HIPAACovered && t.Switches.MFA == switches.Lower
}
