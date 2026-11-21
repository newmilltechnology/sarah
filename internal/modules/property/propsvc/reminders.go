package propsvc

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/notify"
)

// The notify templates this module asks for. Their texts live in the core's
// internal/notify, which alone holds message wording; they use only
// sender_name and date (P0 and P1), never an amount or a name.
const (
	TemplateRentDue  = notify.TemplatePropertyRentDue
	TemplateRentLate = notify.TemplatePropertyRentLate
)

// ActionReminderPlan is the audit action of the reminder planner's read of
// one lease and its residents.
const ActionReminderPlan = "property.reminder_plan"

// RefTypeLease is the notify request's RefType: reminders are about a lease.
const RefTypeLease = "property_lease"

// maxSenderName is the longest value notify accepts for a placeholder.
const maxSenderName = 64

// PlanReminders returns the rent reminders due on the calendar date today,
// for the notify gateway to send: a rent-due reminder ReminderDaysBefore
// days before each active lease's due date, and, with LateNotice on, a late
// notice the day after the grace days end while the lease still owes. One
// request per resident who agreed to the business's channel; each carries a
// key, so the gateway sends it once however often the planner runs. None
// while the module is off, the channel is off, or no sender name is set.
func (s *Service) PlanReminders(ctx context.Context, job authz.SystemJob, tenantID string, today time.Time) ([]notify.Request, error) {
	if err := job.Check(); err != nil || !ids.IsUUID(tenantID) {
		return nil, ErrInvalid
	}
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	cfg, err := s.config.Config(ctx, tenantID)
	if err != nil {
		return nil, ErrInternal
	}
	var ch notify.Channel
	switch cfg.ReminderChannel {
	case property.ChannelEmail:
		ch = notify.ChannelEmail
	case property.ChannelSMS:
		ch = notify.ChannelSMS
	}
	if !cfg.Enabled || ch == "" || cfg.SenderName == "" || utf8.RuneCountInString(cfg.SenderName) > maxSenderName {
		return nil, nil
	}
	leases, err := s.store.ActiveLeases(ctx, tenantID)
	if err != nil {
		return nil, ErrInternal
	}
	var out []notify.Request
	for _, l := range leases {
		for _, period := range []string{property.PeriodOf(today), property.PeriodOf(today.AddDate(0, 1, 0)), property.PeriodOf(today.AddDate(0, 0, -today.Day()))} {
			if !l.Covers(period) {
				continue
			}
			due, err := property.DueOn(period, l.DueDay)
			if err != nil {
				continue
			}
			var tmpl notify.TemplateID
			switch {
			case today.Equal(due.AddDate(0, 0, -cfg.ReminderDaysBefore)):
				tmpl = TemplateRentDue
			case cfg.LateNotice && today.Equal(due.AddDate(0, 0, cfg.GraceDays+1)):
				cs, ps, err := s.store.Ledger(ctx, tenantID, l.ID)
				if err != nil {
					return nil, ErrInternal
				}
				owed, err := property.Balance(cs, ps)
				if err != nil {
					return nil, ErrInternal
				}
				if owed.Cents > 0 {
					tmpl = TemplateRentLate
				}
			}
			if tmpl == "" {
				continue
			}
			if err := s.recordJob(ctx, job, tenantID, ActionReminderPlan, ObjectLease, l.ID, OutcomeAllowed); err != nil {
				return nil, err
			}
			for _, rid := range l.ResidentIDs {
				r, err := s.store.GetResident(ctx, tenantID, rid)
				if err != nil {
					return nil, ErrInternal
				}
				if r.Archived || !consents(r, ch) {
					continue
				}
				out = append(out, notify.Request{
					TenantID: tenantID, TemplateID: tmpl, Channel: ch, ClientRef: ResidentRefPrefix + rid,
					RefType: RefTypeLease, RefID: l.ID,
					Key:  string(tmpl) + ":" + l.ID + ":" + period + ":" + rid + ":" + string(ch),
					Vars: map[string]string{notify.VarSenderName: cfg.SenderName, notify.VarDate: due.Format("January 2")},
				})
			}
		}
	}
	return out, nil
}

func consents(r property.Resident, ch notify.Channel) bool {
	switch ch {
	case notify.ChannelEmail:
		return r.EmailOK && r.Email != ""
	case notify.ChannelSMS:
		return r.SMSOK && r.Phone != ""
	}
	return false
}

// ResidentContacts is the notify gateway's Contacts for this module: the
// resident's address on a channel they agreed to, and only an address in a
// range reserved for tests, while the platform runs on synthetic data.
type ResidentContacts struct {
	Store Store
}

var _ notify.Contacts = ResidentContacts{}

// Address implements notify.Contacts. clientRef is ResidentRefPrefix and
// the resident's id, which needs their consent on every channel, or
// EntryRefPrefix and the id for an entry notice, which follows
// entryReaches. Anything else has no address.
func (c ResidentContacts) Address(ctx context.Context, tenantID, clientRef string, ch notify.Channel) (string, error) {
	residentID, entry := entryRef(clientRef)
	if !entry {
		id, ok := strings.CutPrefix(clientRef, ResidentRefPrefix)
		if !ok {
			return "", notify.ErrNoAddress
		}
		residentID = id
	}
	if !ids.IsUUID(residentID) {
		return "", notify.ErrNoAddress
	}
	r, err := c.Store.GetResident(ctx, tenantID, residentID)
	if errors.Is(err, ErrNotFound) {
		return "", notify.ErrNoAddress
	}
	if err != nil {
		return "", ErrInternal
	}
	if entry && !entryReaches(r, ch) || !entry && (r.Archived || !consents(r, ch)) {
		return "", notify.ErrNoAddress
	}
	to := r.Email
	if ch == notify.ChannelSMS {
		to = r.Phone
	}
	if !notify.IsSyntheticAddress(ch, to) {
		return "", notify.ErrNoAddress
	}
	return to, nil
}
