// Package pgcareteam implements careteam.Store on PostgreSQL, over the
// care_team table (core migrations 0003 and 0009).
//
// Every method checks its ids before any query, runs inside
// tenancy.WithTenant for the clinic, filters by tenant_id as well as row
// level security, and passes values only as bind parameters. No row is ever
// deleted: End sets ended_at where it is NULL.
package pgcareteam

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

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
	addSQL = `INSERT INTO care_team (id, tenant_id, clinician_id, client_ref, started_at)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING started_at`

	endSQL = `UPDATE care_team SET ended_at = $3
		WHERE tenant_id = $1 AND id = $2 AND ended_at IS NULL`

	findSQL = `SELECT started_at, ended_at IS NOT NULL
		FROM care_team
		WHERE tenant_id = $1 AND id = $2`

	listActiveForClientSQL = `SELECT id::text, clinician_id::text, client_ref::text, started_at
		FROM care_team
		WHERE tenant_id = $1 AND client_ref = $2 AND ended_at IS NULL
		ORDER BY started_at, id`

	oneActiveIndex = "care_team_one_active"
	primaryKey     = "care_team_pkey"
	endedCheck     = "care_team_ended_after_start"
)

// Add implements careteam.Store. The partial unique index care_team_one_active
// turns a second active membership into careteam.ErrAlreadyActive.
func (s *Store) Add(ctx context.Context, memberID, tenantID, clinicianID, clientRef string, at time.Time) (careteam.Member, error) {
	if err := careteam.CheckAdd(memberID, tenantID, clinicianID, clientRef, at); err != nil {
		return careteam.Member{}, err
	}
	m := careteam.Member{ID: memberID, TenantID: tenantID, ClinicianID: clinicianID, ClientRef: clientRef}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, addSQL, memberID, tenantID, clinicianID, clientRef, at.UTC().Truncate(time.Microsecond)).
			Scan(&m.StartedAt)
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
// careteam.ErrAlreadyEnded.
func (s *Store) End(ctx context.Context, tenantID, memberID string, at time.Time) error {
	if err := careteam.CheckEnd(tenantID, memberID, at); err != nil {
		return err
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, endSQL, tenantID, memberID, at.UTC().Truncate(time.Microsecond))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			return nil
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
	var out []careteam.Member
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, listActiveForClientSQL, tenantID, clientRef)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = nil
		for rows.Next() {
			m := careteam.Member{TenantID: tenantID}
			if err := rows.Scan(&m.ID, &m.ClinicianID, &m.ClientRef, &m.StartedAt); err != nil {
				return err
			}
			m.StartedAt = m.StartedAt.UTC()
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("pgcareteam: list memberships: %w", err)
	}
	return out, nil
}

// isConstraint reports whether err is a PostgreSQL error with that SQLSTATE
// code on that constraint.
func isConstraint(err error, code, name string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code && pgErr.ConstraintName == name
}
