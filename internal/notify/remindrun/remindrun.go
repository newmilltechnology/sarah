// Package remindrun is the reminder run: for one clinic, it loads the
// reminder settings, reads the upcoming appointments, plans the reminders
// that are due and hands each one to the notifications gateway.
//
// It reads appointments and sends through interfaces. In the server they are
// the core's system reads, made as the in-process reminders job (no route, no
// credential, audited as "system:reminders"), and the gateway. The run itself
// opens no network connection and touches no table.
//
// Privacy: a Report holds counts only. The run never logs and never sees an
// address: the gateway looks it up and holds it for one send.
package remindrun

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/notify"
	"newmill-platform/internal/notify/reminders"
	"newmill-platform/internal/phiguard"
)

// Appointments reads one clinic's booked and confirmed appointments that
// start in [from, to), with each clinician's time zone.
type Appointments interface {
	Upcoming(ctx context.Context, tenantID string, from, to time.Time) ([]reminders.Appointment, error)
}

// Configs loads one clinic's reminder settings.
type Configs interface {
	Load(ctx context.Context, tenantID string) (reminders.Config, error)
}

// Sender is the gateway.
type Sender interface {
	Send(ctx context.Context, req notify.Request) (notify.Outcome, error)
}

// Report says what one run did, in counts only.
type Report struct {
	Off      bool
	Due      int
	Outcomes map[notify.Outcome]int
	Errors   int
	Skipped  reminders.Skipped
}

// lookAhead is how far past the longest offset the run reads appointments:
// quiet hours can move a reminder up to a day earlier.
const lookAhead = 24 * time.Hour

// Date and time layouts for the reminder text, e.g. "Tue 24 Nov", "3:00 pm".
const (
	dateLayout = "Mon 2 Jan"
	timeLayout = "3:04 pm"
)

// ErrMissingDependency is returned by New when a dependency is nil.
var ErrMissingDependency = errors.New("remindrun: missing dependency")

// Runner runs reminders for one clinic at a time.
type Runner struct {
	appts   Appointments
	configs Configs
	send    Sender
}

// New returns a Runner. Every argument is required.
func New(a Appointments, c Configs, s Sender) (*Runner, error) {
	if a == nil || c == nil || s == nil {
		return nil, ErrMissingDependency
	}
	return &Runner{appts: a, configs: c, send: s}, nil
}

// Run sends the reminders of tenantID that are due at now. Settings that
// cannot be used, or a failed read of the appointments, stop the run with an
// internal error; a failed send is counted and the run goes on. Sending a
// reminder twice is prevented by the gateway's send log, so Run may be called
// as often as wanted.
func (r *Runner) Run(ctx context.Context, tenantID string, now time.Time) (Report, error) {
	rep := Report{Outcomes: map[notify.Outcome]int{}}
	cfg, err := r.configs.Load(ctx, tenantID)
	if err != nil {
		return rep, internal()
	}
	if !cfg.Enabled {
		rep.Off = true
		return rep, nil
	}
	var longest time.Duration
	for _, o := range cfg.Offsets {
		longest = max(longest, o)
	}
	appts, err := r.appts.Upcoming(ctx, tenantID, now, now.Add(longest+lookAhead))
	if err != nil {
		return rep, internal()
	}
	// The client's own preferences are enforced where the address is read;
	// here every clinic channel is offered.
	zones := make(map[string]string, len(appts))
	for i := range appts {
		appts[i].ClientChannels = cfg.Channels
		zones[appts[i].ID] = appts[i].TimeZone
	}
	plan, skipped, err := reminders.PlanReport(cfg, appts, now)
	if err != nil {
		return rep, internal()
	}
	rep.Skipped = skipped
	starts := make(map[string]time.Time, len(appts))
	for _, a := range appts {
		starts[a.ID] = a.Start
	}
	for _, rem := range reminders.Due(plan, now) {
		rep.Due++
		loc, err := time.LoadLocation(zones[rem.AppointmentID])
		if err != nil {
			rep.Errors++
			continue
		}
		start := starts[rem.AppointmentID].In(loc)
		out, err := r.send.Send(ctx, notify.Request{
			TenantID:   tenantID,
			TemplateID: notify.TemplateAppointmentReminder,
			Channel:    notify.Channel(rem.Channel),
			ClientRef:  rem.ClientRef,
			RefType:    "appointment",
			RefID:      rem.AppointmentID,
			Key:        rem.Key,
			Vars: map[string]string{
				notify.VarSenderName: cfg.SenderName,
				notify.VarDate:       start.Format(dateLayout),
				notify.VarTime:       start.Format(timeLayout),
			},
		})
		if err != nil {
			rep.Errors++
			continue
		}
		rep.Outcomes[out]++
	}
	return rep, nil
}

func internal() error { return &phiguard.ClientError{Code: phiguard.ErrInternal} }
