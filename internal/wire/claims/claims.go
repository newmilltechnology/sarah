// Package claims is the insurance claims module's wiring.
package claims

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/module"
	claimsMod "newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/claimhttp"
	"newmill-platform/internal/modules/claims/claimspg"
	"newmill-platform/internal/modules/claims/claimsvc"
	"newmill-platform/internal/modules/claims/clearinghouse"
	"newmill-platform/internal/modules/claims/clearinghouse/fakech"
	claimmigrations "newmill-platform/internal/modules/claims/migrations"
	"newmill-platform/internal/modules/claims/x837"
	"newmill-platform/internal/wire/wireutil"
)

// Module is insurance claims. It requires the client record (the customers
// base until step 3 splits it out) and scheduling.
// TODO(plan v2 step 3): require "clinical" once the clinical layer exists as
// a module; no module has that name yet.
//
// Data builds the claims store and service, publishes the service under
// wireutil.ServiceClaims and its ClaimsWillBeFiled alone under
// wireutil.ServiceClaimsCoverage (a claimsvc.Filing: a type assertion on
// it cannot reach the service), and mounts the claims routes. Its only
// clearinghouse is the local fake; the Stedi adapter stays unwired (no
// job, no route, not a setting choice). Nothing yet supplies the 837
// parties, so a submission fails closed with claims_not_configured.
func Module() module.Module {
	return module.Module{Name: "claims", Requires: []string{"customers", "scheduling"}, Migrations: claimmigrations.FS,
		Settings: claimsMod.Settings, Data: func(c *module.Context) error {
			store, err := claimspg.New(c.Pool)
			if err != nil {
				return errors.New("claims store")
			}
			svc, err := claimsvc.New(claimsvc.Deps{
				Store: store, Policies: pgpolicy.New(c.Pool), Writer: audit.NewWriter(pgstore.New(c.Pool)), Settings: c.Settings,
				Providers: map[string]clearinghouse.Provider{claimsMod.ClearinghouseFake: fakech.New(fakech.Options{Now: time.Now})},
				Parties:   noClaimParties{},
			})
			if err != nil {
				return errors.New("claims service")
			}
			if c.Provide(wireutil.ServiceClaims, svc) != nil || c.Provide(wireutil.ServiceClaimsCoverage, svc.Filing()) != nil {
				return errors.New("claims services")
			}
			wireutil.AddRoutes(c, claimhttp.Routes(claimhttp.Deps{Claims: svc}))
			return nil
		}}
}

// noClaimParties is the claims service's Parties until the clinic profile and
// the client record supply them: every call is refused with
// claimsvc.ErrPartiesUnavailable, so Submit sends nothing and answers
// claims_not_configured.
type noClaimParties struct{}

func (noClaimParties) Batch(context.Context, string) (x837.Batch, error) {
	return x837.Batch{}, claimsvc.ErrPartiesUnavailable
}

func (noClaimParties) Item(context.Context, string, claimsMod.Claim) (x837.Item, error) {
	return x837.Item{}, claimsvc.ErrPartiesUnavailable
}
