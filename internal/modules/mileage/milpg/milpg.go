// Package milpg implements mileage.Store on PostgreSQL, over the table of
// migration 22001.
//
// Every method checks its ids before any query, runs inside
// tenancy.WithTenant for the business, filters by tenant_id as well as row
// level security, and passes values only as bind parameters. Each write
// saves its pending audit record (audit_outbox) in the same transaction.
// Nothing is deleted.
package milpg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/mileage"
	"newmill-platform/internal/tenancy"
)

// ErrBadID is returned before any query when an id is not a uuid.
var ErrBadID = errors.New("milpg: id is not a uuid")

// Store is a mileage.Store backed by PostgreSQL.
type Store struct {
	pool      tenancy.Pool
	synthetic bool
}

var _ mileage.Store = (*Store)(nil)

// New returns a Store over pool. synthetic is written on every row.
func New(pool tenancy.Pool, synthetic bool) *Store { return &Store{pool: pool, synthetic: synthetic} }

const (
	cols = `id::text, tenant_id::text, user_id::text, to_char(trip_date, 'YYYY-MM-DD'), tenths, places_enc, purpose, ref_type,
		COALESCE(ref_id::text, ''), status, version, created_by::text, created_at, updated_at, COALESCE(paid_by::text, ''), paid_at,
		paid_tenths, paid_rate`
	getSQL   = `SELECT ` + cols + ` FROM mileage_trips WHERE tenant_id = $1 AND id = $2`
	tripsSQL = `SELECT ` + cols + ` FROM mileage_trips
		WHERE tenant_id = $1 AND ($2::uuid IS NULL OR user_id = $2) AND trip_date >= $3 AND trip_date <= $4
		ORDER BY trip_date, created_at, id`
	insertSQL = `INSERT INTO mileage_trips
		(id, tenant_id, user_id, trip_date, tenths, places_enc, purpose, ref_type, ref_id, status, version, created_by, created_at, updated_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`
	updateSQL = `UPDATE mileage_trips SET trip_date = $3, tenths = $4, places_enc = $5, purpose = $6, ref_type = $7, ref_id = $8,
		status = $9, version = $10, updated_at = $11
		WHERE tenant_id = $1 AND id = $2 AND status = 'submitted' AND version = $10 - 1`
	paidSQL = `UPDATE mileage_trips SET status = 'paid', paid_by = $3, paid_at = $4, paid_tenths = $5, paid_rate = $6,
		version = version + 1, updated_at = $4
		WHERE tenant_id = $1 AND id = $2 AND status = 'submitted'`
)

func checkIDs(list ...string) error {
	for _, id := range list {
		if !ids.IsUUID(id) {
			return ErrBadID
		}
	}
	return nil
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *Store) read(ctx context.Context, tenantID string, fn func(context.Context, pgx.Tx) error) error {
	if err := checkIDs(tenantID); err != nil {
		return err
	}
	return tenancy.WithTenant(ctx, s.pool, tenantID, fn)
}

func (s *Store) write(ctx context.Context, tenantID string, e audit.Event, fn func(context.Context, pgx.Tx) error) error {
	if err := checkIDs(tenantID); err != nil {
		return err
	}
	if e.TenantID != tenantID {
		return errors.New("milpg: audit event is for another business")
	}
	if _, _, err := pgstore.CheckOutboxEvent(e); err != nil {
		return err
	}
	return tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if err := fn(ctx, tx); err != nil {
			return err
		}
		return pgstore.EnqueueTx(ctx, tx, e, "")
	})
}

func scan(row pgx.Row) (mileage.TripRow, error) {
	var r mileage.TripRow
	err := row.Scan(&r.ID, &r.TenantID, &r.UserID, &r.Date, &r.Tenths, &r.Sealed, &r.Purpose, &r.RefType, &r.RefID, &r.Status,
		&r.Version, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt, &r.PaidBy, &r.PaidAt, &r.PaidTenths, &r.PaidRate)
	r.CreatedAt, r.UpdatedAt = r.CreatedAt.UTC(), r.UpdatedAt.UTC()
	if r.PaidAt != nil {
		p := r.PaidAt.UTC()
		r.PaidAt = &p
	}
	return r, err
}

// InsertTrip implements mileage.Store.
func (s *Store) InsertTrip(ctx context.Context, r mileage.TripRow, e audit.Event) error {
	if err := checkIDs(r.ID, r.UserID, r.CreatedBy); err != nil {
		return err
	}
	err := s.write(ctx, r.TenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, insertSQL, r.ID, r.TenantID, r.UserID, r.Date, r.Tenths, r.Sealed, r.Purpose, r.RefType,
			nilIfEmpty(r.RefID), r.Status, r.Version, r.CreatedBy, r.CreatedAt, r.UpdatedAt, s.synthetic)
		return err
	})
	if err != nil {
		return fmt.Errorf("milpg: insert trip: %w", err)
	}
	return nil
}

// UpdateTrip implements mileage.Store.
func (s *Store) UpdateTrip(ctx context.Context, r mileage.TripRow, e audit.Event) error {
	if err := checkIDs(r.ID); err != nil {
		return mileage.ErrNotFound
	}
	err := s.write(ctx, r.TenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, updateSQL, r.TenantID, r.ID, r.Date, r.Tenths, r.Sealed, r.Purpose, r.RefType, nilIfEmpty(r.RefID),
			r.Status, r.Version, r.UpdatedAt)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return mileage.ErrConflict
		}
		return nil
	})
	if errors.Is(err, mileage.ErrConflict) {
		return mileage.ErrConflict
	}
	if err != nil {
		return fmt.Errorf("milpg: update trip: %w", err)
	}
	return nil
}

// GetTrip implements mileage.Store.
func (s *Store) GetTrip(ctx context.Context, tenantID, id string) (mileage.TripRow, error) {
	if err := checkIDs(id); err != nil {
		return mileage.TripRow{}, mileage.ErrNotFound
	}
	var r mileage.TripRow
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		r, err = scan(tx.QueryRow(ctx, getSQL, tenantID, id))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return mileage.TripRow{}, mileage.ErrNotFound
	}
	if err != nil {
		return mileage.TripRow{}, fmt.Errorf("milpg: get trip: %w", err)
	}
	return r, nil
}

// Trips implements mileage.Store.
func (s *Store) Trips(ctx context.Context, tenantID, userID, from, to string) ([]mileage.TripRow, error) {
	if userID != "" {
		if err := checkIDs(userID); err != nil {
			return nil, err
		}
	}
	out := []mileage.TripRow{}
	err := s.read(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, tripsSQL, tenantID, nilIfEmpty(userID), from, to)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scan(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("milpg: trips: %w", err)
	}
	return out, nil
}

// MarkPaid implements mileage.Store.
func (s *Store) MarkPaid(ctx context.Context, tenantID string, paid []mileage.Paid, by string, at time.Time, e audit.Event) error {
	if err := checkIDs(by); err != nil {
		return err
	}
	for _, p := range paid {
		if err := checkIDs(p.TripID); err != nil {
			return mileage.ErrConflict
		}
	}
	err := s.write(ctx, tenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		for _, p := range paid {
			tag, err := tx.Exec(ctx, paidSQL, tenantID, p.TripID, by, at, p.Tenths, p.Rate)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return mileage.ErrConflict
			}
		}
		return nil
	})
	if errors.Is(err, mileage.ErrConflict) {
		return mileage.ErrConflict
	}
	if err != nil {
		return fmt.Errorf("milpg: mark paid: %w", err)
	}
	return nil
}
