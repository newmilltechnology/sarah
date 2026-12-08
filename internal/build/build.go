// Package build names the product a server is built as: the clinic product
// or the property product (Nicky, 2026-11-20), the construction product, or
// the neutral base that carries no industry layer (plan v2). One code base
// serves them all; the assembly a server is built with gives its profile,
// and the profile decides which staff roles an admin may give and which
// words and pages the window shows. It never widens what a role may do.
package build

import (
	"errors"

	"newmill-platform/internal/authz"
)

// Profile is the product this server is.
type Profile string

// The products.
const (
	Clinic       Profile = "clinic"
	Property     Profile = "property"
	Neutral      Profile = "neutral"
	Construction Profile = "construction"
	SwimSchool   Profile = "swimschool"
)

// ErrUnknown is returned by Parse for a value that names no product.
var ErrUnknown = errors.New("build: unknown profile")

// Parse reads a profile's name: empty is Clinic.
func Parse(s string) (Profile, error) {
	switch Profile(s) {
	case "", Clinic:
		return Clinic, nil
	case Property:
		return Property, nil
	case Neutral:
		return Neutral, nil
	case Construction:
		return Construction, nil
	case SwimSchool:
		return SwimSchool, nil
	}
	return "", ErrUnknown
}

// StaffRoles are the roles an admin of this product may give, in the order
// the window offers them. An unknown profile gives none.
func (p Profile) StaffRoles() []authz.Role {
	switch p {
	case Clinic, "":
		return []authz.Role{authz.RoleClinician, authz.RoleFrontDesk, authz.RoleAdmin}
	case Property:
		return []authz.Role{authz.RoleMaintenanceTech, authz.RoleVendor, authz.RoleAdmin}
	case Neutral:
		// authz has no neutral staff role; the front desk is the one clinic
		// role that names no clinical work, so the neutral base offers it.
		return []authz.Role{authz.RoleFrontDesk, authz.RoleAdmin}
	case Construction:
		// The office is the admin; the crew is the field role, with the front
		// desk for office staff who are not admins. Vendors are outside
		// firms and are not offered.
		return []authz.Role{authz.RoleMaintenanceTech, authz.RoleFrontDesk, authz.RoleAdmin}
	case SwimSchool:
		// The swim school build (Nicky, 2026-12-08): the owner is the admin;
		// instructors and the desk are the front desk until core gives the
		// build an instructor role.
		return []authz.Role{authz.RoleFrontDesk, authz.RoleAdmin}
	}
	return nil
}

// Allows reports whether an admin of this product may give role r.
func (p Profile) Allows(r authz.Role) bool {
	for _, x := range p.StaffRoles() {
		if x == r {
			return true
		}
	}
	return false
}

// Name is the profile as the API reports it; the zero value is Clinic.
func (p Profile) Name() string {
	if p == "" {
		return string(Clinic)
	}
	return string(p)
}
