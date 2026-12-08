package main

import (
	"newmill-platform/client/coreclient"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/build"
)

// staffRoleOption is one role the add-staff form offers.
type staffRoleOption struct {
	Value string
	Label string
}

// staffRoleOptions is the roles an admin of build b may give, in the
// build's order and in its words (internal/build), so the form offers only
// what the server takes. An unknown build offers the admin alone.
func staffRoleOptions(b string) []staffRoleOption {
	p, err := build.Parse(b)
	if err != nil {
		return []staffRoleOption{{Value: string(authz.RoleAdmin), Label: "Admin"}}
	}
	var out []staffRoleOption
	for _, r := range p.StaffRoles() {
		out = append(out, staffRoleOption{Value: string(r), Label: p.RoleLabel(r)})
	}
	return out
}

// clinicalBuild is whether me's build offers the clinician role: there the
// clinicians are the ones who hold appointments.
func clinicalBuild(me coreclient.Me) bool {
	p, err := build.Parse(me.Build)
	return err == nil && p.Allows(authz.RoleClinician)
}
