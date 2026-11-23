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
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/clientrecord/clientapi"
	"newmill-platform/internal/modules/clientrecord/clientsvc"
	"newmill-platform/internal/modules/messaging"
	"newmill-platform/internal/modules/messaging/msghttp"
	"newmill-platform/internal/modules/messaging/msgpg"
	"newmill-platform/internal/notify"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/tenants/pgtenants"
)

// The messaging module's adapters: the customers base (until plan v2 step 3,
// the client record) seen through the narrow interfaces messaging declares,
// so the messaging package imports no other module.

// ServiceMessaging is the name the messaging module publishes its service
// under (*messaging.Service).
const ServiceMessaging = "messaging"

// The notifications module's sender and send log, published by the
// reminders work (not yet on main, 2026-11-23). Until they are, the alert
// job has no Run: RunJobs skips it and logs that, and nothing is sent.
const (
	serviceNotifySender  = "notifications.sender"  // notify.Sender
	serviceNotifySendLog = "notifications.sendlog" // notify.SendLog
)

// msgCustomers answers messaging's Customers from the client record, with
// the client record's own access check and audit.
type msgCustomers struct{ clients *clientsvc.Service }

func (m msgCustomers) Visible(ctx context.Context, a authz.Actor, customerID string) (bool, error) {
	_, err := m.clients.GetClientSummary(ctx, a.TenantID, a, customerID)
	if errors.Is(err, clientapi.ErrNotFound) {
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
type msgContacts struct{ clients *clientsvc.Service }

func (m msgContacts) Address(ctx context.Context, tenantID, customerID string, ch notify.Channel) (string, error) {
	var want clientapi.Channel
	switch ch {
	case notify.ChannelEmail:
		want = clientapi.ChannelEmail
	case notify.ChannelSMS:
		want = clientapi.ChannelSMS
	default:
		return "", notify.ErrNoAddress
	}
	addr, err := m.clients.ReminderAddress(ctx, messaging.Job, tenantID, customerID, want)
	if errors.Is(err, clientapi.ErrNotFound) {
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

// messagingAlertJob is the alert job. It has no Run, so RunJobs skips it,
// when anything it needs is missing; then nothing is sent.
func messagingAlertJob(pool *pgxpool.Pool, set *settings.Settings, w *audit.Writer, clients *clientsvc.Service,
	sender notify.Sender, templates notify.Templates, sendLog notify.SendLog) server.Job {
	j := server.Job{Name: messaging.JobName, Every: messaging.JobEvery}
	if pool == nil || set == nil || w == nil || clients == nil || sender == nil || templates == nil || sendLog == nil {
		return j
	}
	gw, err := notify.NewGateway(sender, templates, msgContacts{clients: clients}, msgLevels{t: pgtenants.New(pool)}, sendLog, w)
	if err != nil {
		return j
	}
	a := &messaging.Alerts{Store: msgpg.New(pool), Gateway: gw, Settings: set, Template: messaging.TemplateID, Clock: time.Now}
	j.Run = a.Run
	return j
}

// messagingData builds the service over the field key and the core policy,
// registers the new-message alert with the notifications module, mounts the
// staff routes and the attachment upload kind, and publishes the service as
// ServiceMessaging. Message content is P1 in the neutral build; the clinical
// layer will pass P2. The customer pages wait for the core's customer
// sign-in.
func messagingData(c *module.Context) error {
	clients, ok := module.Get[*clientsvc.Service](c, ServiceClients)
	reg, ok2 := module.Get[*notify.Registry](c, ServiceNotifications)
	if !ok || !ok2 {
		return errors.New("messaging needs the client record and notifications")
	}
	svc, err := messaging.New(messaging.Deps{Store: msgpg.New(c.Pool), Policies: pgpolicy.New(c.Pool),
		Customers: msgCustomers{clients: clients}, Writer: audit.NewWriter(pgstore.New(c.Pool)), Settings: c.Settings,
		FieldKey: c.FieldKey, Class: phiguard.P1})
	if err != nil {
		return errors.New("messaging service")
	}
	if err := reg.Register(messaging.Templates()...); err != nil {
		return errors.New("messaging templates")
	}
	if err := c.Provide(ServiceMessaging, svc); err != nil {
		return errors.New("messaging service name")
	}
	addRoutes(c, msghttp.Routes(svc))
	c.Deps.Data.Uploads = append(c.Deps.Data.Uploads, svc.UploadKindDef())
	return nil
}

// messagingJobs adds the alert job. It runs after every Data hook, so the
// notifications sender, once published, is there.
func messagingJobs(c *module.Context) []server.Job {
	clients, _ := module.Get[*clientsvc.Service](c, ServiceClients)
	sender, _ := module.Get[notify.Sender](c, serviceNotifySender)
	sendLog, _ := module.Get[notify.SendLog](c, serviceNotifySendLog)
	var templates notify.Templates
	if reg, ok := module.Get[*notify.Registry](c, ServiceNotifications); ok && reg != nil {
		templates = reg
	}
	return []server.Job{messagingAlertJob(c.Pool, c.Settings, audit.NewWriter(pgstore.New(c.Pool)), clients, sender, templates, sendLog)}
}
