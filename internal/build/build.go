// Package build names the product a server is built as: the clinic product
// or the property product (Nicky, 2026-11-20), the construction product,
// the swim school (Nicky, 2026-12-08), the neutral base that carries no
// industry layer (plan v2), or one of the
// suites (suites build, 2026-12-07: allied health, accounting, law, med
// spa, trades, pet care, fitness, auto repair, home care, veterinary and
// nonprofit). One code base serves them all; the assembly a server is
// built with gives its profile, and the profile decides which staff roles
// an admin may give, what the window calls each, and which words and pages
// the window shows. It never widens what a role may do.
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

	// The suites (suites build, 2026-12-07).
	Allied     Profile = "allied"     // cash-pay allied health: chiro, physio, massage, OT, speech
	Accounting Profile = "accounting" // accounting and bookkeeping firm
	Law        Profile = "law"        // small law firm
	MedSpa     Profile = "medspa"     // med spa and aesthetics
	Trades     Profile = "trades"     // home-service trades
	PetCare    Profile = "petcare"    // pet grooming, daycare and boarding
	Fitness    Profile = "fitness"    // fitness and yoga studio
	AutoRepair Profile = "autorepair" // auto repair shop
	HomeCare   Profile = "homecare"   // non-medical home care agency
	Vet        Profile = "vet"        // veterinary clinic
	Nonprofit  Profile = "nonprofit"  // church and small nonprofit
)

// ErrUnknown is returned by Parse for a value that names no product.
var ErrUnknown = errors.New("build: unknown profile")

// All is every product, in the order the installer lists them.
func All() []Profile {
	return []Profile{Neutral, Clinic, Property, Construction, SwimSchool, Allied, Accounting, Law, MedSpa, Trades, PetCare, Fitness,
		AutoRepair, HomeCare, Vet, Nonprofit}
}

// Parse reads a profile's name: empty is Clinic.
func Parse(s string) (Profile, error) {
	if s == "" {
		return Clinic, nil
	}
	for _, p := range All() {
		if string(p) == s {
			return p, nil
		}
	}
	return "", ErrUnknown
}

var (
	admin      = authz.RoleAdmin
	clin       = authz.RoleClinician
	desk       = authz.RoleFrontDesk
	tech       = authz.RoleMaintenanceTech
	vendor     = authz.RoleVendor
	instructor = authz.RoleInstructor
)

// roles is each product's roles, in the order the window offers them, and
// the product's own word for each where it is not the role's usual one.
// Outside the clinical layer only the admin and the front desk may open a
// customer's record (the core's policy), so a suite with no clinical layer
// gives its customer-facing staff the front desk role under its own name,
// and its field staff (technicians, attendants) the maintenance role, who
// work on the suite's own records but never open a customer's.
var roles = map[Profile]struct {
	order  []authz.Role
	labels map[authz.Role]string
}{
	Clinic:   {[]authz.Role{clin, desk, admin}, nil},
	Property: {[]authz.Role{tech, vendor, admin}, nil},
	// authz has no neutral staff role; the front desk is the one clinic
	// role that names no clinical work, so the neutral base offers it.
	Neutral: {[]authz.Role{desk, admin}, nil},
	// The office is the admin; the crew is the field role, with the front
	// desk for office staff who are not admins. Vendors are outside firms
	// and are not offered.
	Construction: {[]authz.Role{tech, desk, admin}, map[authz.Role]string{tech: "Crew", desk: "Office"}},
	// The owner is the admin, instructors teach and the desk takes
	// bookings (Nicky, 2026-12-08).
	SwimSchool: {[]authz.Role{instructor, desk, admin}, nil},

	Allied:     {[]authz.Role{clin, desk, admin}, map[authz.Role]string{clin: "Practitioner"}},
	Accounting: {[]authz.Role{desk, admin}, map[authz.Role]string{desk: "Staff"}},
	Law:        {[]authz.Role{desk, admin}, map[authz.Role]string{desk: "Staff"}},
	MedSpa:     {[]authz.Role{clin, desk, admin}, map[authz.Role]string{clin: "Provider"}},
	Trades:     {[]authz.Role{tech, desk, admin}, map[authz.Role]string{tech: "Technician", desk: "Office"}},
	PetCare:    {[]authz.Role{tech, desk, admin}, map[authz.Role]string{tech: "Attendant"}},
	Fitness:    {[]authz.Role{desk, admin}, map[authz.Role]string{desk: "Staff and trainers"}},
	AutoRepair: {[]authz.Role{tech, desk, admin}, map[authz.Role]string{tech: "Technician", desk: "Service advisor"}},
	HomeCare:   {[]authz.Role{clin, desk, admin}, map[authz.Role]string{clin: "Caregiver", desk: "Office"}},
	Vet:        {[]authz.Role{clin, desk, admin}, map[authz.Role]string{clin: "Veterinary team"}},
	Nonprofit:  {[]authz.Role{desk, admin}, map[authz.Role]string{desk: "Staff"}},
}

// StaffRoles are the roles an admin of this product may give, in the order
// the window offers them. An unknown profile gives none.
func (p Profile) StaffRoles() []authz.Role {
	if p == "" {
		p = Clinic
	}
	r, ok := roles[p]
	if !ok {
		return nil
	}
	return append([]authz.Role(nil), r.order...)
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

// RoleLabel is what the window calls role r in this product: the product's
// own word, or the role's usual one.
func (p Profile) RoleLabel(r authz.Role) string {
	if p == "" {
		p = Clinic
	}
	if l := roles[p].labels[r]; l != "" {
		return l
	}
	switch r {
	case admin:
		return "Admin"
	case clin:
		return "Clinician"
	case desk:
		return "Front desk"
	case tech:
		return "Maintenance tech"
	case vendor:
		return "Vendor"
	case instructor:
		return "Instructor"
	}
	return string(r)
}

// Name is the profile as the API reports it; the zero value is Clinic.
func (p Profile) Name() string {
	if p == "" {
		return string(Clinic)
	}
	return string(p)
}
