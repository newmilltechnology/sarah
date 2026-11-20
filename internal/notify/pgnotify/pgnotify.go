// Package pgnotify implements the notifications gateway's SendLog on
// PostgreSQL, over the notify_send_log table (migration 6001), inside
// tenancy.WithTenant so row level security scopes every statement to one
// clinic.
//
// The table holds reminder keys, outcomes and times only: no address, name or
// message text.
package pgnotify

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/notify"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/tenancy"
)

// keyRE matches the keys the table accepts; it is the table's own CHECK.
var keyRE = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)

// ErrInvalid is returned for a bad tenant id, key or outcome, before any
// query. Its text is the invalid code only.
var ErrInvalid error = &phiguard.ClientError{Code: phiguard.ErrInvalid}

// SendLog is a notify.SendLog backed by notify_send_log.
type SendLog struct {
	pool tenancy.Pool
	now  func() time.Time
}

var _ notify.SendLog = (*SendLog)(nil)

// New returns a SendLog over pool.
func New(pool tenancy.Pool) *SendLog { return &SendLog{pool: pool, now: time.Now} }

// Claim reserves key for one send. It reports true when the key was new, or
// when its last outcome was failed (a retry, which counts one more attempt),
// and false otherwise, including while another send of it is in flight. The
// insert and the retry take one statement, so two servers claiming the same
// key at once cannot both win.
func (s *SendLog) Claim(ctx context.Context, tenantID, key string) (bool, error) {
	if !ids.IsUUID(tenantID) || !keyRE.MatchString(key) {
		return false, ErrInvalid
	}
	claimed := false
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var got string
		err := tx.QueryRow(ctx, `INSERT INTO notify_send_log (tenant_id, key, claimed_at)
			VALUES ($1, $2, $3)
			ON CONFLICT (tenant_id, key) DO UPDATE
				SET outcome = NULL, provider_message_id = NULL, finished_at = NULL,
				    claimed_at = EXCLUDED.claimed_at, attempts = notify_send_log.attempts + 1
				WHERE notify_send_log.outcome = 'failed'
			RETURNING key`, tenantID, key, s.now().UTC()).Scan(&got)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		claimed = true
		return nil
	})
	if err != nil {
		return false, errors.New("pgnotify: claim failed")
	}
	return claimed, nil
}

// Finish records the outcome of a claimed key.
func (s *SendLog) Finish(ctx context.Context, tenantID, key string, outcome notify.Outcome, providerMessageID string) error {
	if !ids.IsUUID(tenantID) || !keyRE.MatchString(key) || len(providerMessageID) > 200 {
		return ErrInvalid
	}
	switch outcome {
	case notify.OutcomeSent, notify.OutcomeNoAddress, notify.OutcomeRefused, notify.OutcomeFailed:
	default:
		return ErrInvalid
	}
	var pid any
	if providerMessageID != "" {
		pid = providerMessageID
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE notify_send_log
			SET outcome = $3, provider_message_id = $4, finished_at = $5
			WHERE tenant_id = $1 AND key = $2 AND outcome IS NULL`,
			tenantID, key, string(outcome), pid, s.now().UTC())
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errors.New("not claimed")
		}
		return nil
	})
	if err != nil {
		return errors.New("pgnotify: finish failed")
	}
	return nil
}
