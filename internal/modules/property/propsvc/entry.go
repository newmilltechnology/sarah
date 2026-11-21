package propsvc

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/notify"
)

// TemplateEntryNotice tells residents that maintenance will enter their
// unit on a date. Its text lives in the core's internal/notify and uses only
// sender_name and date: no reason, no unit, no name.
const TemplateEntryNotice = notify.TemplatePropertyEntryNotice

// ActionEntryNoticePlan is the audit action of the entry-notice planner's
// read of one scheduled request and its unit's residents.
const ActionEntryNoticePlan = "property.entry_notice_plan"

// RefTypeRequest is the notify request's RefType for a maintenance request.
const RefTypeRequest = "property_request"

// ResidentRefPrefix marks a ClientRef as a resident's for any other
// message: consent is needed on every channel.
const ResidentRefPrefix = "resident:"

// EntryRefPrefix marks a ClientRef as an entry notice's. Nicky's rule: an
// entry notice goes by email always, whatever the resident chose for other
// messages, and by text too when they agreed to texts. ResidentContacts
// reads the prefix to apply it.
const EntryRefPrefix = "entry:"

// EntryNoticeHorizon is how far ahead a scheduled visit is noticed.
const EntryNoticeHorizon = 14 * 24 * time.Hour

// PlanEntryNotices returns the entry notices for every visit scheduled from
// now up to EntryNoticeHorizon ahead: to each current resident on the
// unit's active lease, an email when they have an address and a text when
// they agreed to texts. The date and time are told in the business's time
// zone setting. Each carries a key of the request, its visit time, the
// resident and the channel, so the gateway sends it once, and again only if
// the visit moves. None while the module is off or no sender name is set;
// ErrInvalid while the time zone is a name the computer does not know.
func (s *Service) PlanEntryNotices(ctx context.Context, job authz.SystemJob, tenantID string, now time.Time) ([]notify.Request, error) {
	if err := job.Check(); err != nil || !ids.IsUUID(tenantID) {
		return nil, ErrInvalid
	}
	cfg, err := s.config.Config(ctx, tenantID)
	if err != nil {
		return nil, ErrInternal
	}
	if !cfg.Enabled || cfg.SenderName == "" || utf8.RuneCountInString(cfg.SenderName) > maxSenderName {
		return nil, nil
	}
	zone, err := cfg.Zone()
	if err != nil {
		return nil, ErrInvalid
	}
	requests, err := s.store.ListRequests(ctx, tenantID, true)
	if err != nil {
		return nil, ErrInternal
	}
	leases, err := s.store.ActiveLeases(ctx, tenantID)
	if err != nil {
		return nil, ErrInternal
	}
	byUnit := map[string]property.Lease{}
	for _, l := range leases {
		byUnit[l.UnitID] = l
	}
	var out []notify.Request
	for _, q := range requests {
		if q.Status != property.Scheduled || q.ScheduledFor == nil {
			continue
		}
		visit := q.ScheduledFor.In(zone)
		if visit.Before(now) || visit.After(now.Add(EntryNoticeHorizon)) {
			continue
		}
		l, ok := byUnit[q.UnitID]
		if !ok {
			continue // a vacant unit: no one to notice
		}
		if err := s.recordJob(ctx, job, tenantID, ActionEntryNoticePlan, ObjectRequest, q.ID, OutcomeAllowed); err != nil {
			return nil, err
		}
		for _, rid := range l.ResidentIDs {
			r, err := s.store.GetResident(ctx, tenantID, rid)
			if err != nil {
				return nil, ErrInternal
			}
			for _, ch := range []notify.Channel{notify.ChannelEmail, notify.ChannelSMS} {
				if !entryReaches(r, ch) {
					continue
				}
				out = append(out, notify.Request{
					TenantID: tenantID, TemplateID: TemplateEntryNotice, Channel: ch, ClientRef: EntryRefPrefix + rid,
					RefType: RefTypeRequest, RefID: q.ID,
					Key:  string(TemplateEntryNotice) + ":" + q.ID + ":" + visit.UTC().Format("2006-01-02T15:04") + ":" + rid + ":" + string(ch),
					Vars: map[string]string{notify.VarSenderName: cfg.SenderName, notify.VarDate: visit.Format("Monday, January 2"), notify.VarTime: visit.Format("3:04 PM")},
				})
			}
		}
	}
	return out, nil
}

// entryReaches is Nicky's entry-notice rule: email whenever there is an
// address, text only with consent; never an archived or erased resident.
func entryReaches(r property.Resident, ch notify.Channel) bool {
	if r.Archived || r.ErasedAt != nil {
		return false
	}
	switch ch {
	case notify.ChannelEmail:
		return r.Email != ""
	case notify.ChannelSMS:
		return r.SMSOK && r.Phone != ""
	}
	return false
}

// entryRef splits an entry notice's ClientRef; ok is false for any other.
func entryRef(clientRef string) (residentID string, ok bool) {
	id, ok := strings.CutPrefix(clientRef, EntryRefPrefix)
	return id, ok && ids.IsUUID(id)
}
