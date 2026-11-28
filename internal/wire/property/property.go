// Package property is the property module's wiring: the staff routes, the
// field worker's and resident's portal pages, and the rent, erase and
// send jobs.
package property

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/build"
	"newmill-platform/internal/fieldweb"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/identity/session/pgsession"
	"newmill-platform/internal/identity/users/pgusers"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/payments/processor"
	propertym "newmill-platform/internal/modules/property"
	propmigrations "newmill-platform/internal/modules/property/migrations"
	"newmill-platform/internal/modules/property/propapi"
	"newmill-platform/internal/modules/property/propfield"
	"newmill-platform/internal/modules/property/proppg"
	"newmill-platform/internal/modules/property/propresident"
	"newmill-platform/internal/modules/property/propsvc"
	"newmill-platform/internal/notify"
	"newmill-platform/internal/notify/pgnotify"
	"newmill-platform/internal/residentweb"
	"newmill-platform/internal/residentweb/residentpg"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/tenants/pgtenants"
	"newmill-platform/internal/uploads"
)

// Module is property management.
func Module() module.Module {
	return module.Module{Name: "property", Requires: []string{"payments", "portal", "reminders"}, Migrations: propmigrations.FS,
		Settings: propertym.Settings, Data: func(c *module.Context) error {
			routes, kinds, err := Routes(c.Pool, c.FieldKey, c.Settings)
			if err != nil {
				return err
			}
			c.Deps.Data.Modules = append(c.Deps.Data.Modules, routes...)
			c.Deps.Data.Uploads = append(c.Deps.Data.Uploads, kinds...)
			return nil
		},
		Jobs: func(c *module.Context) []server.Job {
			// Until the assemblies replace NEWMILL_BUILD, property's jobs run in
			// a property build only, as before.
			if c.Deps.Build != build.Property {
				return nil
			}
			return []server.Job{PropertyRentJob(c.Pool, *c.Deps), PropertyEraseJob(c.Pool, *c.Deps), PropertySendJob(c.Pool, *c.Deps)}
		}}
}

// Routes builds the property module's staff routes over pool, for
// server.Deps.Data.Modules, and its upload kinds (request photos and
// videos), for server.Deps.Data.Uploads. set is the server's settings, so
// the build's locks apply. No card processor is chosen yet: card payments
// stay off whatever the business's setting says, and the processor
// refuses.
func Routes(pool *pgxpool.Pool, fieldKey []byte, set *settings.Settings) ([]server.ModuleRoute, []uploads.Kind, error) {
	svc, err := propertyService(pool, fieldKey, set)
	if err != nil {
		return nil, nil, err
	}
	return propertyRoutes(propapi.Routes(svc)), svc.UploadKinds(), nil
}

// Field builds the field workers' sign-in and pages for the portal
// listener of clinicID. files is the server's upload path (nil: no
// uploads from the phone). set is the server's settings. A module adds
// its phone pages here, one line each.
func Field(pool *pgxpool.Pool, fieldKey []byte, files *uploads.Service, clinicID string, set *settings.Settings) (*fieldweb.Field, error) {
	f, err := fieldweb.New(fieldweb.Deps{
		Users:    pgusers.New(pool),
		Sessions: session.NewManager(pgsession.New(pool), time.Now),
		Audit:    audit.NewWriter(pgstore.New(pool)),
		FieldKey: fieldKey,
		Files:    files,
		ClinicID: clinicID,
		Clock:    time.Now,
	})
	if err != nil {
		return nil, errors.New("field pages")
	}
	if err := PropertyField(pool, fieldKey, f, set); err != nil {
		return nil, errors.New("field pages")
	}
	return f, nil
}

// PropertyField adds the maintenance tech's and vendor's phone pages to
// the field layer f, and makes their job list the page a signed-in worker
// lands on. The settings are read the way the staff routes read them.
func PropertyField(pool *pgxpool.Pool, fieldKey []byte, f *fieldweb.Field, set *settings.Settings) error {
	if f == nil {
		return errors.New("property: field layer is required")
	}
	svc, err := propertyService(pool, fieldKey, set)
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

// ResidentDirectory is who may sign in as a resident: the property
// module's current residents with an active lease, found by their email or
// mobile number. nil (no pool) means the resident portal is off.
func ResidentDirectory(pool *pgxpool.Pool, fieldKey []byte, set *settings.Settings) residentweb.Directory {
	if pool == nil {
		return nil
	}
	svc, err := propertyService(pool, fieldKey, set)
	if err != nil {
		return nil
	}
	return residentDirectory{svc: svc}
}

type residentDirectory struct{ svc *propsvc.Service }

func (d residentDirectory) Find(ctx context.Context, tenantID, channel, address string) (string, bool, error) {
	return d.svc.FindResident(ctx, tenantID, channel, address)
}

func (d residentDirectory) Active(ctx context.Context, tenantID, residentID string) (bool, error) {
	return d.svc.ResidentActive(ctx, tenantID, residentID)
}

// ResidentPages adds the property module's resident pages to p and makes
// the lease page home.
func ResidentPages(pool *pgxpool.Pool, fieldKey []byte, p *residentweb.Portal, set *settings.Settings) error {
	if p == nil {
		return errors.New("property: resident layer is required")
	}
	svc, err := propertyService(pool, fieldKey, set)
	if err != nil {
		return err
	}
	for _, rt := range propresident.Routes(svc) {
		h := rt.Handler
		if err := p.Handle(rt.Pattern, func(w http.ResponseWriter, r *http.Request, who residentweb.Resident) {
			h(w, r, propsvc.ResidentRef{TenantID: who.TenantID, ResidentID: who.ResidentID})
		}); err != nil {
			return errors.New("property resident page")
		}
	}
	if err := p.SetHome(propresident.Prefix + "home"); err != nil {
		return errors.New("property resident home")
	}
	return nil
}

// Resident builds the residents' sign-in and pages for the portal
// listener of clinicID, or nil when no module supplies a directory. Codes
// go to the local dev outbox under dataDir until a sending vendor is
// chosen.
func Resident(pool *pgxpool.Pool, fieldKey []byte, clinicID, dataDir string, set *settings.Settings) (*residentweb.Portal, error) {
	dir := ResidentDirectory(pool, fieldKey, set)
	if dir == nil {
		return nil, nil
	}
	if dataDir == "" {
		return nil, errors.New("resident portal needs a data folder")
	}
	sender, err := residentweb.NewDevSender(filepath.Join(dataDir, "dev-outbox"), time.Now)
	if err != nil {
		return nil, errors.New("resident portal")
	}
	p, err := residentweb.New(residentweb.Deps{Store: residentpg.New(pool), Directory: dir, Sender: sender,
		Audit: audit.NewWriter(pgstore.New(pool)), FieldKey: fieldKey, ClinicID: clinicID, Clock: time.Now})
	if err != nil {
		return nil, errors.New("resident portal")
	}
	if err := ResidentPages(pool, fieldKey, p, set); err != nil {
		return nil, errors.New("resident pages")
	}
	return p, nil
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

func (c propertyConfig) Config(ctx context.Context, tenantID string) (propertym.Config, error) {
	cfg, err := propertym.LoadConfig(ctx, c.set, tenantID)
	if err != nil {
		return propertym.Config{}, err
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

// PropertyRentJob is the rent job as a server job: it posts each active
// lease's rent and late fees for the business's calendar date. The server
// runs on the business's own machine, so its local clock gives that date.
// Missing parts leave the job with no Run, which RunJobs skips and logs.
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

// PropertyEraseJob is the lease-end erase job as a server job: it erases
// the former residents who are due (every lease ended, nothing owed,
// keep-for-N-days passed), their documents, and the photos and videos of
// their requests through the core upload path. With no upload path or
// database it has no Run, which RunJobs skips and logs.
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

// PropertySendJobName and PropertySendEvery name and pace the property send
// job.
const (
	PropertySendJobName = "property_send"
	PropertySendEvery   = 15 * time.Minute
)

// PropertySendJob sends the property module's messages through the core's
// notify gateway: the rent reminders and late notices due today and the
// entry notices for visits scheduled in the next two weeks. The gateway
// sends each once (its send log holds the planners' keys) and audits it.
//
// Messages go to the local DevSender under <data dir>/dev-outbox/notify,
// which sends nothing anywhere and takes synthetic addresses only, until
// Nicky picks an email and text vendor. With no data folder, database or
// settings the job has no Run, which RunJobs skips and logs.
func PropertySendJob(pool *pgxpool.Pool, deps server.Deps) server.Job {
	j := server.Job{Name: PropertySendJobName, Every: PropertySendEvery}
	if pool == nil || deps.Settings == nil || deps.DataDir == "" {
		return j
	}
	svc, err := propertyService(pool, deps.FieldKey, deps.Settings)
	if err != nil {
		return j
	}
	store, err := proppg.New(pool, deps.FieldKey)
	if err != nil {
		return j
	}
	sender, err := notify.NewDevSender(filepath.Join(deps.DataDir, "dev-outbox", "notify"), time.Now)
	if err != nil {
		return j
	}
	gw, err := notify.NewGateway(sender, notify.Builtin(), propsvc.ResidentContacts{Store: store}, propertyLevels{pgtenants.New(pool)},
		pgnotify.New(pool), audit.NewWriter(pgstore.New(pool)))
	if err != nil {
		return j
	}
	job := authz.SystemJob{Name: PropertySendJobName}
	j.Run = func(ctx context.Context, tenantID string) error {
		now := time.Now().In(time.Local)
		rent, err := svc.PlanReminders(ctx, job, tenantID, now)
		if err != nil {
			return err
		}
		entry, err := svc.PlanEntryNotices(ctx, job, tenantID, now)
		if err != nil {
			return err
		}
		var first error
		for _, req := range append(rent, entry...) {
			if _, err := gw.Send(ctx, req); err != nil && first == nil {
				first = err
			}
		}
		return first
	}
	return j
}

// propertyLevels reads a business's notification_content switch, as the
// clinic reminder job does.
type propertyLevels struct{ t *pgtenants.Store }

func (l propertyLevels) Level(ctx context.Context, tenantID string) (switches.Level, error) {
	t, err := l.t.Get(ctx, tenantID)
	if err != nil {
		return switches.Full, err
	}
	return t.Switches.NotificationContent, nil
}
