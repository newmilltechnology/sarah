package serverwire

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/fieldweb"
	"newmill-platform/internal/modules/payments/processor"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propapi"
	"newmill-platform/internal/modules/property/propfield"
	"newmill-platform/internal/modules/property/proppg"
	"newmill-platform/internal/modules/property/propsvc"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/settings/pgsettings"
	"newmill-platform/internal/uploads"
)

// Property builds the property module's staff routes over pool, for
// server.Deps.Data.Modules, and its upload kinds (request photos and
// videos), for server.Deps.Data.Uploads. set is the server's settings, so the build's
// locks apply. No card processor is chosen yet: card payments stay off
// whatever the business's setting says, and the processor refuses.
func Property(pool *pgxpool.Pool, fieldKey []byte, set *settings.Settings) ([]server.ModuleRoute, []uploads.Kind, error) {
	svc, err := propertyService(pool, fieldKey, set)
	if err != nil {
		return nil, nil, err
	}
	return propertyRoutes(propapi.Routes(svc)), svc.UploadKinds(), nil
}

// PropertyField adds the maintenance tech's and vendor's phone pages to the
// field layer f, and makes their job list the page a signed-in worker lands
// on. The settings are read the way the staff routes read them.
func PropertyField(pool *pgxpool.Pool, fieldKey []byte, f *fieldweb.Field) error {
	if f == nil {
		return errors.New("property: field layer is required")
	}
	registry := settings.NewRegistry()
	for _, defs := range ModuleSettings() {
		if err := registry.Register(defs...); err != nil {
			return errors.New("module settings")
		}
	}
	svc, err := propertyService(pool, fieldKey, &settings.Settings{Registry: registry, Store: pgsettings.New(pool)})
	if err != nil {
		return err
	}
	for _, rt := range propfield.Routes(svc) {
		if err := f.Handle(rt.Pattern, fieldweb.Handler(rt.Handler)); err != nil {
			return errors.New("property field page")
		}
	}
	if err := f.SetHome(propfield.Prefix + "jobs"); err != nil {
		return errors.New("property field home")
	}
	return nil
}

func propertyService(pool *pgxpool.Pool, fieldKey []byte, set *settings.Settings) (*propsvc.Service, error) {
	if pool == nil || set == nil {
		return nil, errors.New("property: pool and settings are required")
	}
	store, err := proppg.New(pool, fieldKey)
	if err != nil {
		return nil, errors.New("property store")
	}
	svc, err := propsvc.NewService(store, pgpolicy.New(pool), audit.NewWriter(pgstore.New(pool)),
		noProcessor{}, propertyConfig{set: set}, time.Now)
	if err != nil {
		return nil, errors.New("property service")
	}
	return svc, nil
}

func propertyRoutes(rs []propapi.Route) []server.ModuleRoute {
	out := make([]server.ModuleRoute, 0, len(rs))
	for _, r := range rs {
		out = append(out, server.ModuleRoute{Pattern: r.Pattern, Handler: r.Handler})
	}
	return out
}

// propertyConfig reads a business's property settings from the core. Card
// payments are forced off until a processor is chosen.
type propertyConfig struct{ set *settings.Settings }

func (c propertyConfig) Config(ctx context.Context, tenantID string) (property.Config, error) {
	cfg, err := property.LoadConfig(ctx, c.set, tenantID)
	if err != nil {
		return property.Config{}, err
	}
	cfg.TakeCards = false
	return cfg, nil
}

// errNoProcessor is what noProcessor answers every call with.
var errNoProcessor = errors.New("property: no card processor is chosen")

// noProcessor stands in until a card processor is chosen by name: it
// refuses every charge and refund.
type noProcessor struct{}

func (noProcessor) Name() string { return "none" }

func (noProcessor) Charge(context.Context, processor.ChargeRequest) (processor.ChargeResult, error) {
	return processor.ChargeResult{}, errNoProcessor
}

func (noProcessor) Refund(context.Context, processor.RefundRequest) (processor.RefundResult, error) {
	return processor.RefundResult{}, errNoProcessor
}
