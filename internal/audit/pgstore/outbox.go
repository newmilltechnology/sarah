package pgstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/tenancy"
)

// var _ audit.Outbox keeps Store's outbox methods in step with the
// interface.
var _ audit.Outbox = (*Store)(nil)

// ErrInvalidLimit is returned by Pending for a limit below 1.
var ErrInvalidLimit = errors.New("pgstore: pending limit must be at least 1")

const (
	pendingSQL = `SELECT id, actor_user_id::text, "at", action, object_type, object_id, outcome, source, activates_member::text
		FROM audit_outbox
		WHERE tenant_id = $1 AND delivered_at IS NULL
		ORDER BY id
		LIMIT $2`

	pendingByIDSQL = `SELECT id, actor_user_id::text, "at", action, object_type, object_id, outcome, source, activates_member::text
		FROM audit_outbox
		WHERE tenant_id = $1 AND delivered_at IS NULL AND id = ANY($2)
		ORDER BY id
		FOR UPDATE`

	markDeliveredSQL = `UPDATE audit_outbox SET delivered_at = now()
		WHERE tenant_id = $1 AND id = $2 AND delivered_at IS NULL`

	activateMemberSQL = `UPDATE care_team SET activated_at = $3
		WHERE tenant_id = $1 AND id = $2 AND activated_at IS NULL`

	// InsertOutboxSQL saves one pending audit event. Stores that save a
	// change with its record (pgcareteam) run it in their own transaction.
	InsertOutboxSQL = `INSERT INTO audit_outbox
		(tenant_id, actor_user_id, action, object_type, object_id, outcome, source, "at", activates_member)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`
)

// Pending implements audit.Outbox: tenantID's undelivered events, oldest id
// first, at most limit.
func (s *Store) Pending(ctx context.Context, tenantID string, limit int) ([]audit.PendingEvent, error) {
	tenant, ok := parseCanonicalUUID(tenantID)
	if !ok {
		return nil, ErrInvalidTenantID
	}
	if limit < 1 {
		return nil, ErrInvalidLimit
	}
	var out []audit.PendingEvent
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = queryPending(ctx, tx, tenantID, pendingSQL, tenant, limit)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Deliver implements audit.Outbox. In one transaction under
// tenancy.WithTenant it takes the chain lock Append and AppendChained take,
// reads the named rows still pending (oldest id first, locked for update),
// chains them onto the head, inserts them into audit_log, marks them
// delivered and activates each membership they name. Any error rolls all of
// it back.
func (s *Store) Deliver(ctx context.Context, tenantID string, idList []int64) (int, error) {
	tenant, ok := parseCanonicalUUID(tenantID)
	if !ok {
		return 0, ErrInvalidTenantID
	}
	if len(idList) == 0 {
		return 0, nil
	}
	var n int
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		n = 0
		prev, err := lockAndReadHead(ctx, tx, tenantID, tenant)
		if err != nil {
			return err
		}
		batch, err := queryPending(ctx, tx, tenantID, pendingByIDSQL, tenant, idList)
		if err != nil {
			return err
		}
		for _, p := range batch {
			e := p.Event
			var actor [16]byte
			if e.ActorUserID != "" {
				if actor, ok = parseCanonicalUUID(e.ActorUserID); !ok {
					return ErrInvalidActorUserID
				}
			}
			e.PrevHash = prev
			e.Hash = audit.ComputeHash(e)
			prevHash, err := hexToHashBytes(e.PrevHash)
			if err != nil {
				return fmt.Errorf("pgstore: chain head: %w", err)
			}
			hash, err := hexToHashBytes(e.Hash)
			if err != nil {
				return fmt.Errorf("pgstore: computed hash: %w", err)
			}
			if err := insertEvent(ctx, tx, tenant, actor, e, prevHash, hash); err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, markDeliveredSQL, tenant, p.ID)
			if err != nil {
				return fmt.Errorf("pgstore: mark audit outbox delivered: %w", err)
			}
			if tag.RowsAffected() != 1 {
				return errors.New("pgstore: audit outbox row changed while delivering")
			}
			if p.ActivatesMember != "" {
				if _, err := tx.Exec(ctx, activateMemberSQL, tenant, p.ActivatesMember, e.At.UTC()); err != nil {
					return fmt.Errorf("pgstore: activate care-team membership: %w", err)
				}
			}
			prev = e.Hash
			n++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// CheckOutboxEvent refuses an event before it is saved as pending: the same
// checks AppendChained makes, plus a non-zero At. It returns the tenant and
// actor bytes to bind.
func CheckOutboxEvent(e audit.Event) (tenant [16]byte, actor any, err error) {
	tenant, ok := parseCanonicalUUID(e.TenantID)
	if !ok {
		return tenant, nil, ErrInvalidTenantID
	}
	if e.ActorUserID != "" {
		a, ok := parseCanonicalUUID(e.ActorUserID)
		if !ok {
			return tenant, nil, ErrInvalidActorUserID
		}
		actor = a
	}
	if e.At.IsZero() || hasSubMicroseconds(e.At) {
		return tenant, nil, ErrInvalidAt
	}
	return tenant, actor, nil
}

// EnqueueTx saves e as a pending audit event inside tx, the caller's
// transaction, so the change it records and the record are saved together.
// activatesMember is the membership the event activates, or "".
func EnqueueTx(ctx context.Context, tx pgx.Tx, e audit.Event, activatesMember string) error {
	tenant, actor, err := CheckOutboxEvent(e)
	if err != nil {
		return err
	}
	var activates any
	if activatesMember != "" {
		m, ok := parseCanonicalUUID(activatesMember)
		if !ok {
			return errors.New("pgstore: activated member id is not a lower-case canonical uuid")
		}
		activates = m
	}
	if _, err := tx.Exec(ctx, InsertOutboxSQL,
		tenant, actor, e.Action, e.ObjectType, nilIfEmpty(e.ObjectID),
		e.Outcome, nilIfEmpty(e.Source), e.At.UTC(), activates,
	); err != nil {
		return fmt.Errorf("pgstore: insert audit outbox row: %w", err)
	}
	return nil
}

// queryPending reads pending rows with one of the two pending queries.
func queryPending(ctx context.Context, tx pgx.Tx, tenantID, sql string, args ...any) ([]audit.PendingEvent, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("pgstore: query audit outbox: %w", err)
	}
	defer rows.Close()
	var out []audit.PendingEvent
	for rows.Next() {
		var (
			p         audit.PendingEvent
			actor     *string
			objectID  *string
			source    *string
			activates *string
		)
		if err := rows.Scan(&p.ID, &actor, &p.Event.At, &p.Event.Action, &p.Event.ObjectType,
			&objectID, &p.Event.Outcome, &source, &activates); err != nil {
			return nil, fmt.Errorf("pgstore: read audit outbox: %w", err)
		}
		p.Event.TenantID = tenantID
		p.Event.ActorUserID = textFromNull(actor)
		p.Event.ObjectID = textFromNull(objectID)
		p.Event.Source = textFromNull(source)
		p.Event.At = p.Event.At.In(time.UTC)
		p.ActivatesMember = textFromNull(activates)
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("pgstore: read audit outbox: %w", err)
	}
	return out, nil
}
