// Package reminderjob joins the reminder run to the rest of the server: the
// core's system reads (upcoming appointments from Scheduling, one contact
// address from the Client Record), the clinic's notification_content switch,
// the reminder settings, and the gateway with its send log.
//
// Every read is made as the in-process job authz.SystemJob{Name: "reminders"}:
// it has no route and no credential, and core audits each read with Source
// "system:reminders". This package opens no network connection itself; what
// leaves the process is decided by the notify.Sender it is given, which is
// the local FakeSender until a vendor with a signed BAA is approved.
package reminderjob

import (
	"context"
	"errors"
	"time"

	// The clinic machine may have no Go install and no zone database, and the
	// reminder text gives the time in the clinician's zone. tzdata is in the
	// standard library.
	_ "time/tzdata"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/clientrecord/clientapi"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/notify"
	"newmill-platform/internal/notify/reminders"
	"newmill-platform/internal/notify/remindrun"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
)

// Name is the job's name; its reads are audited as "system:" + Name.
const Name = "reminders"

// Every is how often the job runs for a clinic. A reminder is sent within one
// interval of its time; the planner drops one more than 15 minutes late.
const Every = 5 * time.Minute

// Upcoming is schedsvc.Service's system read.
type Upcoming interface {
	Upcoming(ctx context.Context, job authz.SystemJob, tenantID string, from, to time.Time, zones schedsvc.Zones) ([]schedsvc.UpcomingAppt, error)
}

// Addresses is clientsvc.Service's system read.
type Addresses interface {
	ReminderAddress(ctx context.Context, job authz.SystemJob, tenantID, clientID string, channel clientapi.Channel) (string, error)
}

// Tenants reads a clinic's switches (tenants.Store).
type Tenants interface {
	Get(ctx context.Context, tenantID string) (switches.Tenant, error)
}

// Deps is everything the job needs. All fields are required.
type Deps struct {
	Schedule  Upcoming
	Zones     schedsvc.Zones
	Clients   Addresses
	Tenants   Tenants
	Settings  *settings.Settings
	SendLog   notify.SendLog
	Sender    notify.Sender
	Templates notify.Templates
	Audit     *audit.Writer
	Clock     func() time.Time
}

// ErrMissingDependency is returned by New when a field of Deps is nil.
var ErrMissingDependency = errors.New("reminderjob: missing dependency")

// ErrRun is returned by Run when the run could not be made. It carries no
// detail, so it is safe to log.
var ErrRun = errors.New("reminderjob: run failed")

// Runner runs the reminders of one clinic per call.
type Runner struct {
	run   *remindrun.Runner
	clock func() time.Time
}

// New wires the adapters, the gateway and the run.
func New(d Deps) (*Runner, error) {
	if d.Schedule == nil || d.Zones == nil || d.Clients == nil || d.Tenants == nil || d.Settings == nil ||
		d.SendLog == nil || d.Sender == nil || d.Templates == nil || d.Audit == nil || d.Clock == nil {
		return nil, ErrMissingDependency
	}
	job := authz.SystemJob{Name: Name}
	gw, err := notify.NewGateway(d.Sender, d.Templates, contacts{d.Clients, job}, levels{d.Tenants}, d.SendLog, d.Audit)
	if err != nil {
		return nil, ErrMissingDependency
	}
	run, err := remindrun.New(appointments{d.Schedule, d.Zones, job}, configs{d.Settings}, gw)
	if err != nil {
		return nil, ErrMissingDependency
	}
	return &Runner{run: run, clock: d.Clock}, nil
}

// Run sends the reminders of tenantID that are due now. Its signature is
// the server's job hook. A failed single send is counted by the run and is
// not an error here; the send log lets it be tried again on the next tick.
func (r *Runner) Run(ctx context.Context, tenantID string) error {
	if _, err := r.run.Run(ctx, tenantID, r.clock()); err != nil {
		return ErrRun
	}
	return nil
}

// appointments adapts schedsvc's system read to remindrun.Appointments.
type appointments struct {
	s     Upcoming
	zones schedsvc.Zones
	job   authz.SystemJob
}

func (a appointments) Upcoming(ctx context.Context, tenantID string, from, to time.Time) ([]reminders.Appointment, error) {
	// schedsvc caps one read at MaxListSpan; the run asks for far less.
	if to.Sub(from) > schedsvc.MaxListSpan {
		to = from.Add(schedsvc.MaxListSpan)
	}
	got, err := a.s.Upcoming(ctx, a.job, tenantID, from, to, a.zones)
	if err != nil {
		return nil, err
	}
	out := make([]reminders.Appointment, 0, len(got))
	for _, g := range got {
		out = append(out, reminders.Appointment{
			ID: g.ID, ClientRef: g.ClientRef, ClinicianID: g.ClinicianID,
			Start: g.Start, Status: string(g.Status), TimeZone: g.TimeZone,
		})
	}
	return out, nil
}

// contacts adapts clientsvc's system read to notify.Contacts.
type contacts struct {
	c   Addresses
	job authz.SystemJob
}

func (c contacts) Address(ctx context.Context, tenantID, clientRef string, ch notify.Channel) (string, error) {
	var want clientapi.Channel
	switch ch {
	case notify.ChannelEmail:
		want = clientapi.ChannelEmail
	case notify.ChannelSMS:
		want = clientapi.ChannelSMS
	default:
		return "", notify.ErrNoAddress
	}
	addr, err := c.c.ReminderAddress(ctx, c.job, tenantID, clientRef, want)
	if errors.Is(err, clientapi.ErrNotFound) {
		return "", notify.ErrNoAddress
	}
	if err != nil {
		return "", err
	}
	return addr, nil
}

// levels reads the clinic's notification_content switch.
type levels struct{ t Tenants }

func (l levels) Level(ctx context.Context, tenantID string) (switches.Level, error) {
	t, err := l.t.Get(ctx, tenantID)
	if err != nil {
		return switches.Full, err
	}
	return t.Switches.NotificationContent, nil
}

// configs loads the reminder settings.
type configs struct{ s *settings.Settings }

func (c configs) Load(ctx context.Context, tenantID string) (reminders.Config, error) {
	return reminders.Load(ctx, c.s, tenantID)
}
