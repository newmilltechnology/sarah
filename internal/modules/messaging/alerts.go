package messaging

import (
	"context"
	"errors"
	"strconv"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/notify"
	"newmill-platform/internal/settings"
)

// JobName is the alert job's name; it runs as authz.SystemJob{Name: JobName}.
const JobName = "messaging"

// JobEvery is how often the alert job runs.
const JobEvery = time.Minute

// RefType is the gateway's name for the record an alert is about.
const RefType = "messaging_conversation"

// Sender is the notifications gateway (*notify.Gateway).
type Sender interface {
	Send(ctx context.Context, req notify.Request) (notify.Outcome, error)
}

// Alerts tells customers that a new staff message is waiting, once per
// conversation per quiet period. The alert says who it is from and nothing
// else.
type Alerts struct {
	Store    Store
	Gateway  Sender
	Settings *settings.Settings
	// Template is the alert's template id: TemplateID, or a layer's own.
	Template notify.TemplateID
	Clock    func() time.Time
}

// ErrAlerts is returned by Run when the run could not be made; it carries
// no detail.
var ErrAlerts = errors.New("messaging: alert run failed")

// Run sends the due alerts of one tenant. A conversation is due when a
// staff message newer than the last alert is at least the quiet period old.
// A closed conversation is alerted too, since staff may close it with a
// last message. Every outcome but a failed send moves the alert mark, so one message is
// alerted at most once; a failed send is tried again next run. The send log
// key is the conversation and seq, so a repeat after a crash sends nothing.
func (a *Alerts) Run(ctx context.Context, tenantID string) error {
	if a.Store == nil || a.Gateway == nil || a.Template == "" {
		return ErrAlerts
	}
	clock := a.Clock
	if clock == nil {
		clock = time.Now
	}
	cfg := loadConfig(ctx, a.Settings, tenantID)
	due, err := a.Store.DueAlerts(ctx, tenantID, clock().UTC().Add(-time.Duration(cfg.quietMinutes)*time.Minute))
	if err != nil {
		return ErrAlerts
	}
	var failed bool
	for _, c := range due {
		out, err := a.Gateway.Send(ctx, notify.Request{
			TenantID: tenantID, TemplateID: a.Template, Channel: notify.Channel(cfg.channel),
			ClientRef: c.CustomerID, RefType: RefType, RefID: c.ID,
			Key:  "messaging:" + c.ID + ":" + strconv.Itoa(c.LastStaffSeq),
			Vars: map[string]string{VarSenderName: cfg.senderName},
		})
		if err != nil || out == notify.OutcomeFailed {
			failed = true
			continue
		}
		if err := a.Store.SetAlerted(ctx, tenantID, c.ID, c.LastStaffSeq); err != nil {
			failed = true
		}
	}
	if failed {
		return ErrAlerts
	}
	return nil
}

// Job is the SystemJob the alert run acts as.
var Job = authz.SystemJob{Name: JobName}
