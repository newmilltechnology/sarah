package serverwire

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/build"
	"newmill-platform/internal/careteam"
	"newmill-platform/internal/careteam/pgcareteam"
	"newmill-platform/internal/identity/users/pgusers"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/claimhttp"
	"newmill-platform/internal/modules/claims/claimspg"
	"newmill-platform/internal/modules/claims/claimsvc"
	"newmill-platform/internal/modules/claims/clearinghouse"
	"newmill-platform/internal/modules/claims/clearinghouse/fakech"
	claimmigrations "newmill-platform/internal/modules/claims/migrations"
	"newmill-platform/internal/modules/claims/x837"
	"newmill-platform/internal/modules/clientrecord/clienthttp"
	"newmill-platform/internal/modules/clientrecord/clientpg"
	"newmill-platform/internal/modules/clientrecord/clientsvc"
	clientmigrations "newmill-platform/internal/modules/clientrecord/migrations"
	"newmill-platform/internal/modules/clientrecord/notes"
	"newmill-platform/internal/modules/clientrecord/notes/notespg"
	"newmill-platform/internal/modules/estimates"
	estmigrations "newmill-platform/internal/modules/estimates/migrations"
	"newmill-platform/internal/modules/invoicing"
	"newmill-platform/internal/modules/invoicing/invhttp"
	"newmill-platform/internal/modules/invoicing/invpg"
	"newmill-platform/internal/modules/invoicing/invsvc"
	invmigrations "newmill-platform/internal/modules/invoicing/migrations"
	"newmill-platform/internal/modules/payments"
	paymigrations "newmill-platform/internal/modules/payments/migrations"
	"newmill-platform/internal/modules/payments/paysvc"
	"newmill-platform/internal/modules/payments/paywire"
	"newmill-platform/internal/modules/portal"
	portalmigrations "newmill-platform/internal/modules/portal/migrations"
	"newmill-platform/internal/modules/progressnotes"
	notesmigrations "newmill-platform/internal/modules/progressnotes/migrations"
	"newmill-platform/internal/modules/property"
	propmigrations "newmill-platform/internal/modules/property/migrations"
	"newmill-platform/internal/modules/scheduling/catalogpg"
	schedmigrations "newmill-platform/internal/modules/scheduling/migrations"
	"newmill-platform/internal/modules/scheduling/schedhttp"
	"newmill-platform/internal/modules/scheduling/schedpg"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/modules/videovisits"
	telemigrations "newmill-platform/internal/modules/videovisits/migrations"
	"newmill-platform/internal/notify"
	notifymigrations "newmill-platform/internal/notify/migrations"
	"newmill-platform/internal/notify/reminderjob"
	"newmill-platform/internal/notify/reminders"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
)

// Every module as it plugs in (plan v2, 2026-11-22). Since step 2 the
// client record and scheduling serve their own routes; the services one
// module offers another pass through module.Context (Provide and Get).

// Names under which the clinic modules publish their services.
const (
	ServiceClients        = "clientrecord.clients"  // *clientsvc.Service
	ServiceNotes          = "clientrecord.notes"    // *notes.Service
	ServiceCareTeam       = "clientrecord.careteam" // *careteam.Service
	ServiceSchedule       = "scheduling.schedule"   // *schedsvc.Service
	ServiceApptTypes      = "scheduling.types"      // *catalogpg.Store
	ServiceClaims         = "claims.service"        // *claimsvc.Service
	ServiceClaimsCoverage = "claims.coverage"       // claimsvc.Filing: ClaimsWillBeFiled only
)

func addRoutes(c *module.Context, rs []apihttp.Route) {
	for _, r := range rs {
		c.Deps.Data.Modules = append(c.Deps.Data.Modules, server.ModuleRoute{Pattern: r.Pattern, Handler: r.Handler, MaxBody: r.MaxBody})
	}
}

// ClientRecordModule is the client record: clients, notes and the care team.
func ClientRecordModule() module.Module {
	return module.Module{Name: "clientrecord", Migrations: clientmigrations.FS, Data: func(c *module.Context) error {
		writer := audit.NewWriter(pgstore.New(c.Pool))
		policies := pgpolicy.New(c.Pool)
		store, err := clientpg.New(c.Pool)
		if err != nil {
			return errors.New("client store")
		}
		clients, err := clientsvc.New(store, policies, writer)
		if err != nil {
			return errors.New("client service")
		}
		noteStore, err := notespg.New(c.Pool, c.FieldKey)
		if err != nil {
			return errors.New("note store")
		}
		noteSvc, err := notes.NewService(noteStore, policies, writer, time.Now)
		if err != nil {
			return errors.New("note service")
		}
		team, err := careteam.NewService(pgcareteam.New(c.Pool), writer, "server")
		if err != nil {
			return errors.New("care team service")
		}
		for name, v := range map[string]any{ServiceClients: clients, ServiceNotes: noteSvc, ServiceCareTeam: team} {
			if err := c.Provide(name, v); err != nil {
				return errors.New("client record services")
			}
		}
		relay := c.Deps.Relay
		addRoutes(c, clienthttp.Routes(clienthttp.Deps{Clients: clients, Notes: noteSvc, CareTeam: team,
			Kick: func(tenantID string) {
				if relay != nil {
					_, _ = relay.Run(context.Background(), tenantID)
				}
			}}))
		return nil
	}}
}

// SchedulingModule is appointments and their types.
func SchedulingModule() module.Module {
	return module.Module{Name: "scheduling", Requires: []string{"clientrecord"}, Migrations: schedmigrations.FS,
		Data: func(c *module.Context) error {
			clients, ok := module.Get[*clientsvc.Service](c, ServiceClients)
			if !ok {
				return errors.New("scheduling needs the client record")
			}
			store, err := schedpg.New(c.Pool)
			if err != nil {
				return errors.New("appointment store")
			}
			sched, err := schedsvc.New(store, pgpolicy.New(c.Pool), audit.NewWriter(pgstore.New(c.Pool)), clients, time.Now)
			if err != nil {
				return errors.New("schedule service")
			}
			catalog, err := catalogpg.New(c.Pool)
			if err != nil {
				return errors.New("appointment catalog")
			}
			if c.Provide(ServiceSchedule, sched) != nil || c.Provide(ServiceApptTypes, catalog) != nil {
				return errors.New("scheduling services")
			}
			addRoutes(c, schedhttp.Routes(schedhttp.Deps{Schedule: sched, Types: catalog}))
			return nil
		}}
}

// ProgressNotesModule is note drafts, formats and psychotherapy notes.
func ProgressNotesModule() module.Module {
	return module.Module{Name: "progressnotes", Requires: []string{"clientrecord", "scheduling"},
		Migrations: notesmigrations.FS, Settings: progressnotes.Settings}
}

// PaymentsModule is charges, payments and the ledger. It publishes its
// service as paysvc.ServiceName ("payments") for the modules after it.
func PaymentsModule() module.Module {
	return module.Module{Name: "payments", Migrations: paymigrations.FS, Settings: payments.Settings,
		Data: func(c *module.Context) error {
			svc, err := paywire.New(c.Pool, c.Settings)
			if err != nil {
				return errors.New("payments service")
			}
			return c.Provide(paysvc.ServiceName, svc)
		}}
}

// InvoicingModule is quotes and invoices, a neutral base module. Issuing an
// invoice posts one charge to payments and voiding voids it; payments keeps
// payments, refunds and balances. Prices come from the caller.
//
// TODO(documents): once the documents module is on main, Requires gains
// "documents" and Data passes documents' Put as Files and registers the
// invoice owner (see the invoicing thread's documents hookup). Until then an
// invoice issues without a PDF, and POST /v1/invoices/{id}/pdf answers
// internal.
func InvoicingModule() module.Module {
	return module.Module{Name: "invoicing", Requires: []string{"payments"}, Migrations: invmigrations.FS,
		Settings: invoicing.Settings, Data: func(c *module.Context) error {
			pay, ok := module.Get[*paysvc.Service](c, paysvc.ServiceName)
			if !ok || c.Settings == nil {
				return errors.New("invoicing needs payments and settings")
			}
			store, err := invpg.New(c.Pool)
			if err != nil {
				return errors.New("invoicing store")
			}
			svc, err := invsvc.New(invsvc.Deps{Store: store, Policies: pgpolicy.New(c.Pool),
				Writer: audit.NewWriter(pgstore.New(c.Pool)), Charges: pay, Config: c.Settings, Clock: time.Now, Zone: time.Local})
			if err != nil {
				return errors.New("invoicing service")
			}
			if c.Provide(invsvc.ServiceName, svc) != nil {
				return errors.New("invoicing services")
			}
			addRoutes(c, invhttp.Routes(svc))
			return nil
		}}
}

// ServiceNotifications is the name the notifications module publishes its
// template registry under (*notify.Registry).
const ServiceNotifications = "notifications"

// NotificationsModule is the notifications base module: the send log, and
// the registry each sending module adds its own wording to in its Data hook.
// Its Jobs hook runs after every module's Data hook and freezes the
// registry, so no wording is added once the server runs.
func NotificationsModule() module.Module {
	return module.Module{Name: "notifications", Migrations: notifymigrations.FS,
		Data: func(c *module.Context) error { return c.Provide(ServiceNotifications, notify.NewRegistry()) },
		Jobs: func(c *module.Context) []server.Job {
			if reg, ok := module.Get[*notify.Registry](c, ServiceNotifications); ok {
				reg.Freeze()
			}
			return nil
		}}
}

// RemindersModule is appointment reminders through the notify gateway. It
// registers its wording with the notifications module.
func RemindersModule() module.Module {
	return module.Module{Name: "reminders", Requires: []string{"clientrecord", "scheduling", "notifications"},
		Settings: reminders.Settings,
		Data: func(c *module.Context) error {
			reg, ok := module.Get[*notify.Registry](c, ServiceNotifications)
			if !ok {
				return errors.New("reminders: no notifications registry")
			}
			return reg.Register(reminders.Templates()...)
		},
		Jobs: func(c *module.Context) []server.Job {
			clients, _ := module.Get[*clientsvc.Service](c, ServiceClients)
			sched, _ := module.Get[*schedsvc.Service](c, ServiceSchedule)
			var templates notify.Templates
			if reg, ok := module.Get[*notify.Registry](c, ServiceNotifications); ok && reg != nil {
				templates = reg
			}
			return []server.Job{reminderjob.Job(c.Pool, *c.Deps, clients, sched, templates)}
		}}
}

// ClaimsModule is insurance claims. It requires the client record (the
// customers base until step 3 splits it out) and scheduling.
// TODO(plan v2 step 3): require "clinical" once the clinical layer exists as
// a module; no module has that name yet.
//
// Data builds the claims store and service, publishes the service under
// ServiceClaims and its ClaimsWillBeFiled alone under ServiceClaimsCoverage
// (a claimsvc.Filing: a type assertion on it cannot reach the service), and
// mounts the claims routes. Its only clearinghouse is the local fake; the
// Stedi adapter stays unwired (no job, no route, not a setting choice).
// Nothing yet supplies the 837 parties, so a submission fails closed with
// claims_not_configured.
func ClaimsModule() module.Module {
	return module.Module{Name: "claims", Requires: []string{"clientrecord", "scheduling"}, Migrations: claimmigrations.FS,
		Settings: claims.Settings, Data: func(c *module.Context) error {
			store, err := claimspg.New(c.Pool)
			if err != nil {
				return errors.New("claims store")
			}
			svc, err := claimsvc.New(claimsvc.Deps{
				Store: store, Policies: pgpolicy.New(c.Pool), Writer: audit.NewWriter(pgstore.New(c.Pool)), Settings: c.Settings,
				Providers: map[string]clearinghouse.Provider{claims.ClearinghouseFake: fakech.New(fakech.Options{Now: time.Now})},
				Parties:   noClaimParties{},
			})
			if err != nil {
				return errors.New("claims service")
			}
			if c.Provide(ServiceClaims, svc) != nil || c.Provide(ServiceClaimsCoverage, svc.Filing()) != nil {
				return errors.New("claims services")
			}
			addRoutes(c, claimhttp.Routes(claimhttp.Deps{Claims: svc}))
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

func (noClaimParties) Item(context.Context, string, claims.Claim) (x837.Item, error) {
	return x837.Item{}, claimsvc.ErrPartiesUnavailable
}

// TelehealthModule is video visits, a neutral module: a host meets a guest
// on video for a scheduled appointment. The clinical layer gives it its words
// (see clinicalVideoWords). Its routes ride on the portal listener.
func TelehealthModule() module.Module {
	return module.Module{Name: "videovisits", Requires: []string{"scheduling"}, Migrations: telemigrations.FS, Settings: videovisits.Settings}
}

// EstimatesModule is Good Faith Estimates and superbills.
func EstimatesModule() module.Module {
	return module.Module{Name: "estimates", Requires: []string{"clientrecord", "scheduling"}, Migrations: estmigrations.FS,
		Settings: estimates.Settings, Data: func(c *module.Context) error {
			clients, ok1 := module.Get[*clientsvc.Service](c, ServiceClients)
			sched, ok2 := module.Get[*schedsvc.Service](c, ServiceSchedule)
			if !ok1 || !ok2 {
				return errors.New("estimates needs the client record and scheduling")
			}
			est, err := Estimates(c.Pool, clients, sched, c.Settings, pgusers.New(c.Pool), time.Local)
			if err != nil {
				return err
			}
			// Optional: with the Claims module in the build, a client it
			// will file claims for is not self-pay unless staff say so.
			if cov, ok := module.Get[claimsvc.Filing](c, ServiceClaimsCoverage); ok {
				est.Coverage = cov
			}
			addRoutes(c, est.Routes())
			return nil
		}}
}

// PortalModule is the portal: the public pages frame, booking requests and
// (until plan v2 moves them to the clinical layer) intake forms. Its tables
// and settings plug in here. It has no Data hook and no Jobs: its staff
// routes are built with its own public listener, which is off unless
// NEWMILL_PORTAL_ADDR is set and which the registry has no hook for, so
// cmd/server builds both through Wired.Portal, from the services clientrecord
// and scheduling published in the module context.
func PortalModule() module.Module {
	return module.Module{Name: "portal", Requires: []string{"clientrecord", "scheduling"}, Migrations: portalmigrations.FS, Settings: portal.Settings}
}

// PropertyModule is property management.
func PropertyModule() module.Module {
	return module.Module{Name: "property", Requires: []string{"payments", "portal", "reminders"}, Migrations: propmigrations.FS,
		Settings: property.Settings, Data: func(c *module.Context) error {
			routes, kinds, err := Property(c.Pool, c.FieldKey, c.Settings)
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

// The assemblies: which modules a build carries.

// All is every module: the build as it has been until now.
func All() []module.Module {
	return []module.Module{ClientRecordModule(), SchedulingModule(), ProgressNotesModule(), PaymentsModule(), InvoicingModule(), NotificationsModule(), RemindersModule(), ClaimsModule(),
		TelehealthModule(), EstimatesModule(), PortalModule(), PropertyModule()}
}

// Neutral is the core alone, for now; the neutral base modules join it as
// they are split out (plan v2 steps 2 to 5).
func Neutral() []module.Module { return nil }

// ModuleSettings is every module's settings declarations in All.
func ModuleSettings() [][]settings.Def { return module.Settings(All()) }
