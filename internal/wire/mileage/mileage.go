// Package mileage wires the mileage base module into a build: its table,
// its settings, its service and its staff routes under /v1/mileage.
package mileage

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/build"
	"newmill-platform/internal/identity/users/pgusers"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/documents"
	mileagem "newmill-platform/internal/modules/mileage"
	milmigrations "newmill-platform/internal/modules/mileage/migrations"
	"newmill-platform/internal/modules/mileage/milhttp"
	"newmill-platform/internal/modules/mileage/milpg"
	"newmill-platform/internal/wire/wireutil"
)

// Module is mileage, a neutral base module: trips staff drive for work,
// the daily commute taken off, and each pay period's claim per person,
// marked paid and downloaded as a file. It requires no module. When the
// build has documents, a trip may point at any record registered there as
// a documents owner (such as a work site) that the person may read.
func Module() module.Module {
	return module.Module{Name: mileagem.ModuleName, Migrations: milmigrations.FS, Settings: mileagem.Settings,
		Data: func(c *module.Context) error {
			if c.Settings == nil {
				return errors.New("mileage needs settings")
			}
			set, relay := c.Settings, c.Deps.Relay
			var refOK func(context.Context, authz.Actor, string, string) error
			if docs, ok := module.Get[*documents.Service](c, documents.ServiceName); ok {
				reg := docs.Owners()
				refOK = func(ctx context.Context, a authz.Actor, typ, id string) error {
					o, ok := reg.Owner(typ)
					if !ok || o.MayRead == nil {
						return errors.New("mileage: unknown reference")
					}
					return o.MayRead(ctx, a, id)
				}
			}
			svc, err := mileagem.New(mileagem.Deps{
				Store:    milpg.New(c.Pool, false),
				Writer:   audit.NewWriter(pgstore.New(c.Pool)),
				FieldKey: c.FieldKey,
				Driver:   mileagem.DefaultDriver,
				Office:   officeRoles(c.Server.Build),
				Config: func(ctx context.Context, tenantID string) (mileagem.Config, error) {
					return mileagem.LoadConfig(ctx, set, tenantID)
				},
				Staff: pgusers.New(c.Pool),
				RefOK: refOK,
				Now:   time.Now,
				Kick: func(tenantID string) {
					if relay != nil {
						_, _ = relay.Run(context.Background(), tenantID)
					}
				},
			})
			if err != nil {
				return errors.New("mileage service")
			}
			if err := c.Provide(mileagem.ServiceName, svc); err != nil {
				return errors.New("mileage service")
			}
			wireutil.AddRoutes(c, milhttp.Routes(svc))
			return nil
		}}
}

// officeRoles is who besides the administrator does the office's mileage
// work: in the construction build, the front desk too (Nicky, 2026-11-30).
// Other builds keep it to admins.
func officeRoles(b string) func(authz.Role) bool {
	if b != string(build.Construction) {
		return nil
	}
	return func(r authz.Role) bool { return r == authz.RoleFrontDesk }
}
