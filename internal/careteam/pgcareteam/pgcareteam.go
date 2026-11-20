// Package pgcareteam implements careteam.Store on PostgreSQL, over the
// care_team table (core migrations 0003, 0009 and 0012).
//
// Every method checks its ids before any query, runs inside
// tenancy.WithTenant for the clinic, filters by tenant_id as well as row
// level security, and passes values only as bind parameters. No row is ever
// deleted: End sets ended_at where it is NULL.
//
// Add and End save the change and its pending audit_outbox row in one
// transaction (migration 0012), so neither exists without the other. An
// added row has activated_at NULL until the relay has moved its record into
// the chain (pgstore.Store.Deliver).
package pgcareteam

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/careteam"
	"newmill-platform/internal/tenancy"
)

// Store is a careteam.Store backed by the care_team table.
type Store struct {
	pool tenancy.Pool
}

var _ careteam.Store = (*Store)(nil)

// New returns a Store over pool.
func New(pool tenancy.Pool) *Store { return &Store{pool: pool} }

const (
	addSQL = `INSERT INTO care_team (id, tenant_id, clinician_id, client_ref, started_at, activated_at)
		VALUES ($1, $2, $3, $4, $5, NULL)
		RETURNING started_at`

	endSQL = `UPDATE care_team SET ended_at = $3
		WHERE tenant_id = $1 AND id = $2 AND ended_at IS NULL`

	findSQL = `SELECT started_at, ended_at IS NOT NULL
		FROM care_team
		WHERE tenant_id = $1 AND id = $2`

	memberColumns = `id::text, clinician_id::text, client_ref::text, started_at, ended_at, activated_at`

	listActiveForClientSQL = `SELECT ` + memberColumns + `
		FROM care_team
		WHERE tenant_id = $1 AND client_ref = $2 AND ended_at IS NULL
		ORDER BY started_at, id`

	pendingForTenantSQL = `SELECT ` + memberColumns + `
		FROM care_team
		WHERE tenant_id = $1
		  AND ((ended_at IS NULL AND activated_at IS NULL)
		    OR (ended_at IS NOT NULL AND id::text IN (
		        SELECT object_id FROM audit_outbox
		        WHERE tenant_id = $1 AND delivered_at IS NULL AND object_type = $2)))
		ORDER BY started_at, id`

	oneActiveIndex = "care_team_one_active"
	primaryKey     = "care_team_pkey"
	endedCheck     = "care_team_ended_after_start"
)

// Add implements careteam.Store. The partial unique index care_team_one_active
// counts a pending row as active, so a second add is careteam.ErrAlreadyActive.
func (s *Store) Add(ctx context.Context, memberID, tenantID, clinicianID, clientRef string, at time.Time, e audit.Event) (careteam.Member, error) {
	if err := careteam.CheckAdd(memberID, tenantID, clinicianID, clientRef, at, e); err != nil {
		return careteam.Member{}, err
	}
	if _, _, err := pgstore.CheckOutboxEvent(e); err != nil {
		return careteam.Member{}, careteam.ErrBadEvent
	}
	m := careteam.Member{ID: memberID, TenantID: tenantID, ClinicianID: clinicianID, ClientRef: clientRef}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, addSQL, memberID, tenantID, clinicianID, clientRef, at.UTC().Truncate(time.Microsecond)).
			Scan(&m.StartedAt); err != nil {
			return err
		}
		return pgstore.EnqueueTx(ctx, tx, e, memberID)
	})
	if err != nil {
		if isConstraint(err, "23505", oneActiveIndex) {
			return careteam.Member{}, careteam.ErrAlreadyActive
		}
		if isConstraint(err, "23505", primaryKey) {
			return careteam.Member{}, careteam.ErrDuplicateID
		}
		return careteam.Member{}, fmt.Errorf("pgcareteam: add membership: %w", err)
	}
	m.StartedAt = m.StartedAt.UTC()
	return m, nil
}

// End implements careteam.Store. When no row changes it looks the id up in
// the same transaction: no row is careteam.ErrNotFound, an ended one is
// careteam.ErrAlreadyEnded. Nothing is enqueued unless the row changed.
func (s *Store) End(ctx context.Context, tenantID, memberID string, at time.Time, e audit.Event) error {
	if err := careteam.CheckEnd(tenantID, memberID, at, e); err != nil {
		return err
	}
	if _, _, err := pgstore.CheckOutboxEvent(e); err != nil {
		return careteam.ErrBadEvent
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, endSQL, tenantID, memberID, at.UTC().Truncate(time.Microsecond))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			return pgstore.EnqueueTx(ctx, tx, e, "")
		}
		var (
			started time.Time
			ended   bool
		)
		switch err := tx.QueryRow(ctx, findSQL, tenantID, memberID).Scan(&started, &ended); {
		case errors.Is(err, pgx.ErrNoRows):
			return careteam.ErrNotFound
		case err != nil:
			return err
		case ended:
			return careteam.ErrAlreadyEnded
		default:
			return careteam.ErrNotFound
		}
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, careteam.ErrNotFound), errors.Is(err, careteam.ErrAlreadyEnded):
		return err
	case isConstraint(err, "23514", endedCheck):
		return careteam.ErrEndBeforeStart
	default:
		return fmt.Errorf("pgcareteam: end membership: %w", err)
	}
}

// ListActiveForClient implements careteam.Store.
func (s *Store) ListActiveForClient(ctx context.Context, tenantID, clientRef string) ([]careteam.Member, error) {
	if err := careteam.CheckIDs(tenantID, clientRef); err != nil {
		return nil, err
	}
	out, err := s.query(ctx, tenantID, listActiveForClientSQL, tenantID, clientRef)
	if err != nil {
		return nil, fmt.Errorf("pgcareteam: list memberships: %w", err)
	}
	return out, nil
}

// PendingForTenant implements careteam.Store.
func (s *Store) PendingForTenant(ctx context.Context, tenantID string) ([]careteam.Member, error) {
	if err := careteam.CheckIDs(tenantID); err != nil {
		return nil, err
	}
	out, err := s.query(ctx, tenantID, pendingForTenantSQL, tenantID, careteam.ObjectType)
	if err != nil {
		return nil, fmt.Errorf("pgcareteam: list pending memberships: %w", err)
	}
	return out, nil
}

// query reads memberColumns rows in the clinic's transaction.
func (s *Store) query(ctx context.Context, tenantID, sql string, args ...any) ([]careteam.Member, error) {
	var out []careteam.Member
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = nil
		for rows.Next() {
			m := careteam.Member{TenantID: tenantID}
			if err := rows.Scan(&m.ID, &m.ClinicianID, &m.ClientRef, &m.StartedAt, &m.EndedAt, &m.ActivatedAt); err != nil {
				return err
			}
			m.StartedAt = m.StartedAt.UTC()
			m.EndedAt = utcPtr(m.EndedAt)
			m.ActivatedAt = utcPtr(m.ActivatedAt)
			out = append(out, m)
		}
		return rows.Err()
	})
	return out, err
}

// utcPtr returns t in UTC, or nil.
func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// isConstraint reports whether err is a PostgreSQL error with that SQLSTATE
// code on that constraint.
func isConstraint(err error, code, name string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code && pgErr.ConstraintName == name
}
