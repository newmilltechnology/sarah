package serverwire

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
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
	svc, err := propertyPortalService(pool, fieldKey)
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

// propertyPortalService is the property service the portal listener uses,
// reading settings through every module's declared settings.
func propertyPortalService(pool *pgxpool.Pool, fieldKey []byte) (*propsvc.Service, error) {
	registry := settings.NewRegistry()
	for _, defs := range ModuleSettings() {
		if err := registry.Register(defs...); err != nil {
			return nil, errors.New("module settings")
		}
	}
	return propertyService(pool, fieldKey, &settings.Settings{Registry: registry, Store: pgsettings.New(pool)})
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

// PropertyRentJobName is the rent job's name; its changes are audited as
// "system:" + this name.
const PropertyRentJobName = "property_rent"

// PropertyRentEvery is how often the rent job runs. Each charge is posted
// once, so a run that finds nothing new adds nothing.
const PropertyRentEvery = time.Hour

// PropertyRentJob is the rent job as a server job, for serverwire.Jobs: it
// posts each active lease's rent and late fees for the business's calendar
// date. The server runs on the business's own machine, so its local clock
// gives that date. Missing parts leave the job with no Run, which RunJobs
// skips and logs.
func PropertyRentJob(pool *pgxpool.Pool, deps server.Deps) server.Job {
	j := server.Job{Name: PropertyRentJobName, Every: PropertyRentEvery}
	if pool == nil || deps.Settings == nil {
		return j
	}
	svc, err := propertyService(pool, deps.FieldKey, deps.Settings)
	if err != nil {
		return j
	}
	job := authz.SystemJob{Name: PropertyRentJobName}
	j.Run = func(ctx context.Context, tenantID string) error {
		_, err := svc.PostRent(ctx, job, tenantID, time.Now().In(time.Local))
		return err
	}
	return j
}

// PropertyEraseEvery is how often the erase job runs. A resident becomes
// due on a calendar day, so hourly is soon enough.
const PropertyEraseEvery = time.Hour

// PropertyEraseJob is the lease-end erase job as a server job, for
// serverwire.Jobs: it erases the former residents who are due (every lease
// ended, nothing owed, keep-for-N-days passed), their documents, and the
// photos and videos of their requests through the core upload path. With
// no upload path or database it has no Run, which RunJobs skips and logs.
func PropertyEraseJob(pool *pgxpool.Pool, deps server.Deps) server.Job {
	j := server.Job{Name: propsvc.EraseJobName, Every: PropertyEraseEvery}
	if pool == nil || deps.Settings == nil || deps.Data.Files == nil {
		return j
	}
	svc, err := propertyService(pool, deps.FieldKey, deps.Settings)
	if err != nil {
		return j
	}
	job, files := authz.SystemJob{Name: propsvc.EraseJobName}, deps.Data.Files
	j.Run = func(ctx context.Context, tenantID string) error {
		_, err := svc.EraseDue(ctx, job, tenantID, time.Now().In(time.Local), files)
		return err
	}
	return j
}
