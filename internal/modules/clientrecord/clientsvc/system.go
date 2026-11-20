package clientsvc

import (
	"context"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/clientrecord"
	"newmill-platform/internal/modules/clientrecord/clientapi"
	"newmill-platform/internal/phiguard"
)

// ReminderAddress returns, to a system job (the reminder run), the one
// address for channel of an active client whose contact preferences allow
// reminders on that channel: the email for ChannelEmail, the phone for
// ChannelSMS. Anything else (unknown client, not active, channel not
// allowed, no address) is clientapi.ErrNotFound. Every call is audited as
// client_record.read on the client, with no actor user and the job's
// Source. The address is P1 PHI: never log it.
func (s *Service) ReminderAddress(ctx context.Context, job authz.SystemJob, tenantID, clientID string, channel clientapi.Channel) (string, error) {
	if err := job.Check(); err != nil || !ids.IsUUID(tenantID) || !ids.IsUUID(clientID) {
		return "", clientapi.ErrNotFound
	}
	record := func(oc outcome) error {
		if err := s.writer.Record(ctx, audit.Event{TenantID: tenantID, Action: auditAction, ObjectType: auditObjectType,
			ObjectID: clientID, Outcome: string(oc), Source: job.Source()}); err != nil {
			return &phiguard.ClientError{Code: phiguard.ErrInternal}
		}
		return nil
	}
	c, found, err := s.store.Get(ctx, tenantID, clientID)
	if err != nil {
		_ = record(outcomeError)
		return "", &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	addr := ""
	if found && c.Status == clientrecord.StatusActive && allows(c.ContactPrefs, channel) {
		switch channel {
		case clientapi.ChannelEmail:
			addr = c.Email
		case clientapi.ChannelSMS:
			addr = c.Phone
		}
	}
	if addr == "" {
		if err := record(outcomeDenied); err != nil {
			return "", err
		}
		return "", clientapi.ErrNotFound
	}
	if err := record(outcomeAllowed); err != nil {
		return "", err
	}
	return addr, nil
}

func allows(p clientrecord.ContactPrefs, ch clientapi.Channel) bool {
	for _, c := range p.Channels {
		if c == ch {
			return true
		}
	}
	return false
}
