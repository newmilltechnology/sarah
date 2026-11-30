//go:build !assembly || a_property

package seeddemo

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	propertyassembly "newmill-platform/internal/assembly/property"
	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/customers/custpg"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/modules/payments"
	propertym "newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/proplayer"
	"newmill-platform/internal/modules/property/propsvc"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/settings/pgsettings"
	propertywire "newmill-platform/internal/wire/property"
)

// Property makes one synthetic property company over pool (the property
// build's migrations already applied): its admin and one maintenance
// tech, property management turned on, one residential property with two
// units, and one resident (a customer record, property step 6) on an
// active lease of the first unit. Every
// record goes through the property module's service, so it is audited. It
// is not HIPAA-covered. It returns the company id and the text of its two
// logins, which holds passwords and TOTP secrets: write it only to a file
// the caller creates, never to a log.
func Property(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	id, people, err := seedTenant(ctx, pool, fieldKey, "SYNTH Property Company", false, []seat{
		{authz.RoleAdmin, "SYNTH Admin"}, {authz.RoleMaintenanceTech, "SYNTH Maintenance Tech"}})
	if err != nil {
		return "", "", err
	}
	admin := people[0]
	registry := settings.NewRegistry()
	if err := registry.Register(settings.CoreDefs()...); err != nil {
		return "", "", errors.New("core settings")
	}
	for _, defs := range module.Settings(propertyassembly.Modules()) {
		if err := registry.Register(defs...); err != nil {
			return "", "", errors.New("module settings")
		}
	}
	set := &settings.Settings{Registry: registry, Store: pgsettings.New(pool)}
	if err := set.Set(ctx, id, propertym.KeyEnabled, "true", admin.id, now); err != nil {
		return "", "", errors.New("turn property management on")
	}
	// Residents are customer records (property step 6): the seed makes
	// them through the customers service, with the property layer's words.
	custStore, err := custpg.New(pool)
	if err != nil {
		return "", "", errors.New("customer store")
	}
	clients, err := custsvc.New(custStore, pgpolicy.New(pool), audit.NewWriter(pgstore.New(pool)))
	if err != nil {
		return "", "", errors.New("customer service")
	}
	if err := proplayer.Register(clients.Registry()); err != nil {
		return "", "", errors.New("property layer")
	}
	svc, err := propertywire.Service(pool, fieldKey, set, propertywire.People(clients))
	if err != nil {
		return "", "", errors.New("property service")
	}
	a := authz.Actor{TenantID: id, UserID: admin.id, Role: authz.RoleAdmin, MFAVerified: true}
	p, err := svc.CreateProperty(ctx, a, propsvc.PropertyInput{Name: "SYNTH Maple Court", Street: "100 SYNTH Street",
		City: "Springfield", Region: "IL", PostalCode: "62701", Kind: propertym.Residential})
	if err != nil {
		return "", "", errors.New("property")
	}
	var units []string
	for _, label := range []string{"SYNTH 1A", "SYNTH 1B"} {
		u, err := svc.CreateUnit(ctx, a, p.ID, propsvc.UnitInput{Label: label, Bedrooms: 2, Bathrooms: 1, SquareFeet: 850,
			MarketRent: payments.Dollars(125000), Status: propertym.Vacant})
		if err != nil {
			return "", "", errors.New("units")
		}
		units = append(units, u.ID)
	}
	r, err := svc.CreateResident(ctx, a, propsvc.ResidentInput{FirstName: "SYNTH", LastName: "Resident",
		Email: "synth.resident." + id[:8] + "@example.test", EmailOK: true})
	if err != nil {
		return "", "", errors.New("resident")
	}
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	l, err := svc.CreateLease(ctx, a, propsvc.LeaseInput{UnitID: units[0], ResidentIDs: []string{r.ID}, Start: start,
		Rent: payments.Dollars(125000), Deposit: payments.Dollars(125000)})
	if err != nil {
		return "", "", errors.New("lease")
	}
	if _, err := svc.ActivateLease(ctx, a, l.ID); err != nil {
		return "", "", errors.New("activate lease")
	}
	chainOK, err := verifyChain(ctx, pool, id)
	if err != nil || !chainOK {
		return "", "", errors.New("audit chain check")
	}
	return id, credentialsText("property company", id, people), nil
}
