// Package build names the product a server is built as: the clinic product
// or the property product (Nicky, 2026-11-20). One code base serves both; the
// profile decides which staff roles an admin may give and which words and
// pages the window shows. It never widens what a role may do.
package build

import (
	"errors"

	"newmill-platform/internal/authz"
)

// Profile is the product this server is.
type Profile string

// The two products.
const (
	Clinic   Profile = "clinic"
	Property Profile = "property"
)

// ErrUnknown is returned by Parse for a value that names no product.
var ErrUnknown = errors.New("build: unknown profile")

// Parse reads NEWMILL_BUILD: empty is Clinic.
func Parse(s string) (Profile, error) {
	switch Profile(s) {
	case "", Clinic:
		return Clinic, nil
	case Property:
		return Property, nil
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
