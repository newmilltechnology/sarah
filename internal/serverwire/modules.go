package serverwire

import (
	"context"
	"errors"
	"path/filepath"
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
	"newmill-platform/internal/modules/messaging"
	msgmigrations "newmill-platform/internal/modules/messaging/migrations"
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
	"newmill-platform/internal/modules/reporting"
	"newmill-platform/internal/modules/reporting/reporthttp"
	"newmill-platform/internal/modules/scheduling/catalogpg"
	schedmigrations "newmill-platform/internal/modules/scheduling/migrations"
	"newmill-platform/internal/modules/scheduling/schedhttp"
	"newmill-platform/internal/modules/scheduling/schedpg"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/modules/stafftime"
	stmigrations "newmill-platform/internal/modules/stafftime/migrations"
	"newmill-platform/internal/modules/stafftime/sthttp"
	"newmill-platform/internal/modules/stafftime/stpg"
	"newmill-platform/internal/modules/videovisits"
	telemigrations "newmill-platform/internal/modules/videovisits/migrations"
	"newmill-platform/internal/notify"
	notifymigrations "newmill-platform/internal/notify/migrations"
	"newmill-platform/internal/notify/pgnotify"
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

// Names under which the notifications module publishes its services.
const (
	// ServiceNotifications is the template registry (*notify.Registry):
	// each sending module registers its wording in its own Data hook.
	ServiceNotifications = "notifications"
	// ServiceNotifySender is the build's sender (notify.Sender).
	ServiceNotifySender = "notifications.sender"
	// ServiceNotifySendLog is the send log (notify.SendLog), table 6001.
	ServiceNotifySendLog = "notifications.sendlog"
)

// NotificationsModule is the notifications base module. It owns the send
// log table and publishes the template registry, the sender and the send
// log; a sending module Requires "notifications" and builds its own
// notify.NewGateway from them, with its own Contacts.
//
// The sender is published before the data folder is known, as a
// notify.DeferredSender that fails every send until the Jobs hook gives it
// the dev outbox, <data>/dev-outbox/notify: a local file that sends nothing
// anywhere and takes synthetic addresses only. A real email/SMS vendor
// replaces it only after Nicky approves one with a signed BAA (Work Order
// 000200, D2). The Jobs hook runs after every module's Data hook, so it
// also freezes the registry: no wording is added once the server runs.
func NotificationsModule() module.Module {
	return module.Module{Name: "notifications", Migrations: notifymigrations.FS,
		Data: func(c *module.Context) error {
			if err := c.Provide(ServiceNotifications, notify.NewRegistry()); err != nil {
				return err
			}
			if err := c.Provide(ServiceNotifySender, &notify.DeferredSender{}); err != nil {
				return err
			}
			if c.Pool == nil {
				return nil // no database: no send log, so no sending module gets a Run
			}
			return c.Provide(ServiceNotifySendLog, pgnotify.New(c.Pool))
		},
		Jobs: func(c *module.Context) []server.Job {
			if reg, ok := module.Get[*notify.Registry](c, ServiceNotifications); ok {
				reg.Freeze()
			}
			sender, ok := module.Get[*notify.DeferredSender](c, ServiceNotifySender)
			if ok && c.Deps != nil && c.Deps.DataDir != "" && !sender.Ready() {
				if dev, err := notify.NewDevSender(filepath.Join(c.Deps.DataDir, "dev-outbox", "notify"), time.Now); err == nil {
					_ = sender.Set(dev)
				}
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
			// Interfaces stay nil when a service is missing (never a typed
			// nil), so the job is built without a Run.
			var templates notify.Templates
			if reg, ok := module.Get[*notify.Registry](c, ServiceNotifications); ok && reg != nil {
				templates = reg
			}
			sender, _ := module.Get[notify.Sender](c, ServiceNotifySender)
			sendLog, _ := module.Get[notify.SendLog](c, ServiceNotifySendLog)
			return []server.Job{reminderjob.Job(c.Pool, *c.Deps, clients, sched, templates, sender, sendLog)}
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

// MessagingModule is secure messaging between staff and customers, a
// neutral base module (its hooks are in messaging.go).
func MessagingModule() module.Module {
	return module.Module{Name: messaging.Name, Requires: []string{"clientrecord", "notifications"}, Migrations: msgmigrations.FS,
		Settings: messaging.Settings, Data: messagingData, Jobs: messagingJobs}
}

// ReportingModule is reporting: reports, dashboards and CSV export, a
// neutral base module. It comes first in an assembly, so every module after
// it may add its own reports to the registry it publishes as
// reporting.ServiceName, when module.Get finds it (no Requires entry). It
// owns no tables and no queries: each report runs through its own module's
// service as the signed-in actor. Its Jobs hook runs after every Data hook
// and closes the registry.
func ReportingModule() module.Module {
	return module.Module{Name: "reporting", Settings: reporting.Settings,
		Data: func(c *module.Context) error {
			reg := reporting.NewRegistry()
			var set reporting.SettingsReader
			if c.Settings != nil {
				set = c.Settings
			}
			svc, err := reporting.New(reg, pgpolicy.New(c.Pool), audit.NewWriter(pgstore.New(c.Pool)), set)
			if err != nil {
				return errors.New("reporting service")
			}
			if err := c.Provide(reporting.ServiceName, reg); err != nil {
				return errors.New("reporting registry")
			}
			addRoutes(c, reporthttp.Routes(reporthttp.Deps{Reports: svc}))
			return nil
		},
		Jobs: func(c *module.Context) []server.Job {
			if reg, ok := module.Get[*reporting.Registry](c, reporting.ServiceName); ok {
				reg.Close()
			}
			return nil
		}}
}

// StaffTimeModule is staff time, a neutral base module: clock in and out,
// timesheets, approval, and a payroll export file (CSV) an administrator
// downloads. It connects to no payroll vendor. It reads scheduling's
// "scheduling.staff" optionally, with no Requires (R: core, 2026-11-23);
// until that service is on main, timesheets show no scheduled hours.
func StaffTimeModule() module.Module {
	return module.Module{Name: stafftime.ModuleName, Migrations: stmigrations.FS, Settings: stafftime.Settings,
		Data: func(c *module.Context) error {
			if c.Settings == nil {
				return errors.New("staff time needs settings")
			}
			set, relay := c.Settings, c.Deps.Relay
			svc, err := stafftime.New(stafftime.Deps{
				Store:  stpg.New(c.Pool, false),
				Writer: audit.NewWriter(pgstore.New(c.Pool)),
				Config: func(ctx context.Context, tenantID string) (stafftime.Config, error) {
					return stafftime.LoadConfig(ctx, set, tenantID)
				},
				Staff: pgusers.New(c.Pool),
				Now:   time.Now,
				Kick: func(tenantID string) {
					if relay != nil {
						_, _ = relay.Run(context.Background(), tenantID)
					}
				},
			})
			if err != nil {
				return errors.New("staff time service")
			}
			if err := c.Provide(stafftime.ServiceTime, svc); err != nil {
				return errors.New("staff time service")
			}
			addRoutes(c, sthttp.Routes(svc))
			return nil
		}}
}

// The assemblies: which modules a build carries.

// All is every module: the build as it has been until now.
func All() []module.Module {
	return []module.Module{
		ReportingModule(),
		ClientRecordModule(),
		SchedulingModule(),
		ProgressNotesModule(),
		PaymentsModule(),
		NotificationsModule(),
		RemindersModule(),
		ClaimsModule(),
		TelehealthModule(),
		EstimatesModule(),
		PortalModule(),
		PropertyModule(),
		StaffTimeModule(),
		TasksModule(),
		MessagingModule(),
		InvoicingModule(),
		// A new module adds its own line here, in Requires order.
	}
}

// Neutral is the core alone, for now; the neutral base modules join it as
// they are split out (plan v2 steps 2 to 5).
func Neutral() []module.Module { return nil }

// ModuleSettings is every module's settings declarations in All.
func ModuleSettings() [][]settings.Def { return module.Settings(All()) }
