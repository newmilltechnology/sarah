// Package messaging is the secure messaging module's wiring: the
// customers base (until plan v2 step 3, the client record) seen through
// the narrow interfaces messaging declares, so the messaging package
// imports no other module.
package messaging

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/modules/customers/custsvc"
	messagingm "newmill-platform/internal/modules/messaging"
	msgmigrations "newmill-platform/internal/modules/messaging/migrations"
	"newmill-platform/internal/modules/messaging/msghttp"
	"newmill-platform/internal/modules/messaging/msgpg"
	"newmill-platform/internal/notify"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/tenants/pgtenants"
	"newmill-platform/internal/wire/wireutil"
)

// msgCustomers answers messaging's Customers from the client record, with
// the client record's own access check and audit.
type msgCustomers struct{ clients *custsvc.Service }

func (m msgCustomers) Visible(ctx context.Context, a authz.Actor, customerID string) (bool, error) {
	_, err := m.clients.GetSummary(ctx, a.TenantID, a, customerID)
	if errors.Is(err, custapi.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// msgContacts gives the gateway a customer's alert address, read by the
// messaging job through the client record's system read (which applies the
// client's contact preferences and audits the read).
type msgContacts struct{ clients *custsvc.Service }

func (m msgContacts) Address(ctx context.Context, tenantID, customerID string, ch notify.Channel) (string, error) {
	var want custapi.Channel
	switch ch {
	case notify.ChannelEmail:
		want = custapi.ChannelEmail
	case notify.ChannelSMS:
		want = custapi.ChannelSMS
	default:
		return "", notify.ErrNoAddress
	}
	addr, err := m.clients.ContactAddress(ctx, messagingm.Job, tenantID, customerID, want)
	if errors.Is(err, custapi.ErrNotFound) {
		return "", notify.ErrNoAddress
	}
	if err != nil {
		return "", err
	}
	return addr, nil
}

// msgLevels reads the business's notification_content switch.
type msgLevels struct{ t *pgtenants.Store }

func (l msgLevels) Level(ctx context.Context, tenantID string) (switches.Level, error) {
	t, err := l.t.Get(ctx, tenantID)
	if err != nil {
		return switches.Full, err
	}
	return t.Switches.NotificationContent, nil
}

// alertJob is the alert job. It has no Run, so RunJobs skips it, when
// anything it needs is missing; then nothing is sent.
func alertJob(pool *pgxpool.Pool, set *settings.Settings, w *audit.Writer, clients *custsvc.Service,
	sender notify.Sender, templates notify.Templates, sendLog notify.SendLog) server.Job {
	j := server.Job{Name: messagingm.JobName, Every: messagingm.JobEvery}
	if pool == nil || set == nil || w == nil || clients == nil || sender == nil || templates == nil || sendLog == nil {
		return j
	}
	gw, err := notify.NewGateway(sender, templates, msgContacts{clients: clients}, msgLevels{t: pgtenants.New(pool)}, sendLog, w)
	if err != nil {
		return j
	}
	a := &messagingm.Alerts{Store: msgpg.New(pool), Gateway: gw, Settings: set, Template: messagingm.TemplateID, Clock: time.Now}
	j.Run = a.Run
	return j
}

// Module is secure messaging between staff and customers, a neutral base
// module. Message content is P1 in the neutral build; the clinical layer
// will pass P2. The customer pages wait for the core's customer sign-in.
func Module() module.Module {
	return module.Module{Name: messagingm.Name, Requires: []string{"customers", "notifications"}, Migrations: msgmigrations.FS,
		Settings: messagingm.Settings, Data: data, Jobs: jobs}
}

// data builds the service over the field key and the core policy,
// registers the new-message alert with the notifications module, mounts
// the staff routes and the attachment upload kind, and publishes the
// service as wireutil.ServiceMessaging.
func data(c *module.Context) error {
	clients, ok := module.Get[*custsvc.Service](c, wireutil.ServiceCustomers)
	reg, ok2 := module.Get[*notify.Registry](c, wireutil.ServiceNotifications)
	if !ok || !ok2 {
		return errors.New("messaging needs the client record and notifications")
	}
	svc, err := messagingm.New(messagingm.Deps{Store: msgpg.New(c.Pool), Policies: pgpolicy.New(c.Pool),
		Customers: msgCustomers{clients: clients}, Writer: audit.NewWriter(pgstore.New(c.Pool)), Settings: c.Settings,
		FieldKey: c.FieldKey, Class: phiguard.P1})
	if err != nil {
		return errors.New("messaging service")
	}
	if err := reg.Register(messagingm.Templates()...); err != nil {
		return errors.New("messaging templates")
	}
	if err := c.Provide(wireutil.ServiceMessaging, svc); err != nil {
		return errors.New("messaging service name")
	}
	wireutil.AddRoutes(c, msghttp.Routes(svc))
	c.Deps.Data.Uploads = append(c.Deps.Data.Uploads, svc.UploadKindDef())
	return nil
}

// jobs adds the alert job. It runs after every Data hook, so the
// notifications sender, once published, is there.
func jobs(c *module.Context) []server.Job {
	clients, _ := module.Get[*custsvc.Service](c, wireutil.ServiceCustomers)
	sender, _ := module.Get[notify.Sender](c, wireutil.ServiceNotifySender)
	sendLog, _ := module.Get[notify.SendLog](c, wireutil.ServiceNotifySendLog)
	var templates notify.Templates
	if reg, ok := module.Get[*notify.Registry](c, wireutil.ServiceNotifications); ok && reg != nil {
		templates = reg
	}
	return []server.Job{alertJob(c.Pool, c.Settings, audit.NewWriter(pgstore.New(c.Pool)), clients, sender, templates, sendLog)}
}
