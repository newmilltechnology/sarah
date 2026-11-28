package serverwire

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/customerweb"
	"newmill-platform/internal/customerweb/customerpg"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/property/propresident"
	"newmill-platform/internal/modules/property/propsvc"
)

// ServiceCustomersDirectory is the name the customers module publishes
// its directory under (who is a customer, found by email or mobile
// number): a service that satisfies customerweb.Directory by shape
// (custapi.Directory does). The core reaches it through the module
// context and imports no module.
const ServiceCustomersDirectory = "customers.directory"

// ServiceCustomersRegistry is the name the customers module publishes
// its registry under; its Words are what the build calls its customers
// (the words /v1/me carries).
const ServiceCustomersRegistry = "customers.registry"

// customerWords is the shape the customers registry must have for the
// /v1/me words: the core names no module type.
type customerWords interface {
	Words() map[string]string
}

// customerWordFunc returns the server's words reader over the registry
// the customers module published, and reports whether there is one.
func customerWordFunc(c *module.Context) (func(ctx context.Context, tenantID string) map[string]string, bool) {
	reg, ok := module.Get[customerWords](c, ServiceCustomersRegistry)
	if !ok {
		return nil, false
	}
	return func(context.Context, string) map[string]string { return reg.Words() }, true
}

// Customer builds the customers' sign-in and the pages registered behind
// it, for the portal listener of clinicID. The directory is the service
// the customers module publishes as "customers.directory"; no directory
// (no customers module, or one that publishes none) means no customer
// portal: nil, nil. Codes go to the local dev outbox under dataDir until
// a sending vendor is chosen.
func Customer(pool *pgxpool.Pool, fieldKey []byte, clinicID, dataDir string, w *Wired) (*customerweb.Portal, error) {
	if w == nil {
		return nil, nil
	}
	dir, ok := module.Get[customerweb.Directory](w.ctx, ServiceCustomersDirectory)
	if !ok || dir == nil {
		return nil, nil
	}
	if dataDir == "" {
		return nil, errors.New("customer portal needs a data folder")
	}
	sender, err := customerweb.NewDevSender(filepath.Join(dataDir, "dev-outbox"), time.Now)
	if err != nil {
		return nil, errors.New("customer portal")
	}
	p, err := customerweb.New(customerweb.Deps{Store: customerpg.New(pool), Directory: dir, Sender: sender,
		Audit: audit.NewWriter(pgstore.New(pool)), FieldKey: fieldKey, ClinicID: clinicID, Clock: time.Now})
	if err != nil {
		return nil, errors.New("customer portal")
	}
	return p, nil
}

// PropertyAccountPages adds the property module's resident pages to the
// customer portal p as property's account pages, under
// /portal/account/property/, and makes the lease page home. The property
// module's pages keep their content (its move onto the customers module
// is property's step 6); only the paths they register under change.
func PropertyAccountPages(pool *pgxpool.Pool, fieldKey []byte, p *customerweb.Portal) error {
	if p == nil {
		return errors.New("property: customer portal is required")
	}
	svc, err := propertyPortalService(pool, fieldKey)
	if err != nil {
		return err
	}
	for _, rt := range propresident.Routes(svc) {
		h := rt.Handler
		if err := p.Handle(rt.Pattern, func(w http.ResponseWriter, r *http.Request, who customerweb.Customer) {
			h(w, r, propsvc.ResidentRef{TenantID: who.TenantID, ResidentID: who.CustomerID})
		}); err != nil {
			return errors.New("property account page")
		}
	}
	if err := p.SetHome(propresident.Prefix + "home"); err != nil {
		return errors.New("property account home")
	}
	return nil
}
