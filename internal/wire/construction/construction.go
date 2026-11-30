// Package construction wires the construction industry layer into a
// build: its tables, its service, its staff routes under /v1/construction,
// and its owner types in the documents registry (which forms reads too).
package construction

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
	constructionm "newmill-platform/internal/modules/construction"
	"newmill-platform/internal/modules/construction/conhttp"
	"newmill-platform/internal/modules/construction/conpg"
	conmigrations "newmill-platform/internal/modules/construction/migrations"
	"newmill-platform/internal/modules/documents"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/wire/wireutil"
)

// officeRoles is who besides the administrator does the office's work: in
// the construction build, the front desk (office staff; Nicky,
// 2026-11-30). Other builds that carry the layer keep it to admins.
func officeRoles(b string) func(authz.Role) bool {
	if b != string(build.Construction) {
		return nil
	}
	return func(r authz.Role) bool { return r == authz.RoleFrontDesk }
}

// Module is the construction layer: job sites, site logs, safety checks,
// hazards and the crew board. It requires documents, whose owner registry
// it adds three types to. Every staff role but a vendor counts as crew
// (construction.DefaultCrew) until core gives the build its own roles.
func Module() module.Module {
	return module.Module{Name: constructionm.ModuleName, Requires: []string{documents.Name}, Migrations: conmigrations.FS,
		Data: func(c *module.Context) error {
			if c.Settings == nil {
				return errors.New("construction needs settings")
			}
			set, relay := c.Settings, c.Deps.Relay
			svc, err := constructionm.New(constructionm.Deps{
				Store:    conpg.New(c.Pool, false),
				Writer:   audit.NewWriter(pgstore.New(c.Pool)),
				FieldKey: c.FieldKey,
				Crew:     constructionm.DefaultCrew,
				Office:   officeRoles(c.Server.Build),
				Location: set.Location,
				Now:      time.Now,
				Kick: func(tenantID string) {
					if relay != nil {
						_, _ = relay.Run(context.Background(), tenantID)
					}
				},
			})
			if err != nil {
				return errors.New("construction service")
			}
			if err := c.Provide(constructionm.ServiceName, svc); err != nil {
				return errors.New("construction service")
			}
			docs, ok := module.Get[*documents.Service](c, documents.ServiceName)
			if !ok {
				return errors.New("construction: documents service")
			}
			// Class P1: site text, photos and incident reports can name people.
			for _, o := range []documents.Owner{
				{Type: constructionm.OwnerSite, Module: constructionm.ModuleName, Class: phiguard.P1,
					Exists: svc.SiteExists, MayRead: svc.MayReadSite, MayWrite: svc.MayWriteSite},
				{Type: constructionm.OwnerLog, Module: constructionm.ModuleName, Class: phiguard.P1,
					Exists: svc.LogExists, MayRead: svc.MayReadLog, MayWrite: svc.MayWriteLog},
				{Type: constructionm.OwnerCheck, Module: constructionm.ModuleName, Class: phiguard.P1,
					Exists: svc.CheckExists, MayRead: svc.MayReadCheck, MayWrite: svc.MayWriteCheck},
			} {
				if err := docs.Owners().AddOwner(o); err != nil {
					return errors.New("construction: documents owner")
				}
			}
			wireutil.AddRoutes(c, conhttp.Routes(svc))
			return nil
		}}
}
