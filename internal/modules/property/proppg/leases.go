package proppg

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
)

const leaseCols = `l.id::text, l.tenant_id::text, l.unit_id::text, l.start_on, l.end_on, l.rent_cents, l.deposit_cents, l.currency,
	l.due_day, l.status, l.ended_on, l.synthetic, l.created_at,
	ARRAY(SELECT r.resident_id::text FROM property_lease_residents r
	      WHERE r.tenant_id = l.tenant_id AND r.lease_id = l.id ORDER BY r.position)`

func scanLease(row scanner) (property.Lease, error) {
	var l property.Lease
	var currency, status string
	var end, endedOn *time.Time
	if err := row.Scan(&l.ID, &l.TenantID, &l.UnitID, &l.Start, &end, &l.Rent.Cents, &l.Deposit.Cents, &currency,
		&l.DueDay, &status, &endedOn, &l.Synthetic, &l.CreatedAt, &l.ResidentIDs); err != nil {
		return property.Lease{}, err
	}
	l.Rent.Currency, l.Deposit.Currency = currency, currency
	l.Status, l.Start, l.CreatedAt = property.LeaseStatus(status), l.Start.UTC(), l.CreatedAt.UTC()
	l.End, l.EndedOn = utcPtr(end), utcPtr(endedOn)
	return l, nil
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// InsertLease implements propsvc.Store. The lease and its residents go in
// one transaction; a second active lease on a unit is a conflict.
func (s *Store) InsertLease(ctx context.Context, l property.Lease, by string) error {
	if err := l.Validate(); err != nil {
		return err
	}
	if !optionalUUIDsOK(by) {
		return ErrInvalid
	}
	return s.tx(ctx, l.TenantID, "insert lease", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO property_leases
			(id, tenant_id, unit_id, start_on, end_on, rent_cents, deposit_cents, currency, due_day, status, ended_on,
			 created_by, synthetic, created_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, $10, $11, $12::uuid, $13, $14)`,
			l.ID, l.TenantID, l.UnitID, l.Start, l.End, l.Rent.Cents, l.Deposit.Cents, l.Rent.Currency, l.DueDay,
			string(l.Status), l.EndedOn, nullable(by), l.Synthetic, l.CreatedAt.UTC())
		if err != nil {
			if constraint(err) == "property_leases_one_active_per_unit" {
				return propsvc.ErrConflict
			}
			return classify(err)
		}
		for i, r := range l.ResidentIDs {
			if _, err := tx.Exec(ctx, `INSERT INTO property_lease_residents (tenant_id, lease_id, resident_id, position)
				VALUES ($1::uuid, $2::uuid, $3::uuid, $4)`, l.TenantID, l.ID, r, i); err != nil {
				return classify(err)
			}
		}
		return nil
	})
}

// GetLease implements propsvc.Store.
func (s *Store) GetLease(ctx context.Context, tenantID, id string) (property.Lease, error) {
	if !uuidsOK(id) {
		return property.Lease{}, ErrInvalid
	}
	var l property.Lease
	err := s.tx(ctx, tenantID, "get lease", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		l, err = scanLease(tx.QueryRow(ctx, `SELECT `+leaseCols+` FROM property_leases l WHERE l.id = $1::uuid AND l.tenant_id = $2::uuid`, id, tenantID))
		return one(err)
	})
	return l, err
}

// ListLeases implements propsvc.Store, newest first. An empty unitID lists
// every lease.
func (s *Store) ListLeases(ctx context.Context, tenantID, unitID string) ([]property.Lease, error) {
	if !optionalUUIDsOK(unitID) {
		return nil, ErrInvalid
	}
	var out []property.Lease
	err := s.tx(ctx, tenantID, "list leases", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+leaseCols+` FROM property_leases l
			WHERE l.tenant_id = $1::uuid AND ($2::uuid IS NULL OR l.unit_id = $2::uuid)
			ORDER BY l.created_at DESC, l.id DESC`, tenantID, nullable(unitID))
		if err != nil {
			return err
		}
		out, err = collect(rows, scanLease)
		return err
	})
	return out, err
}

// ActiveLeases implements propsvc.Store, oldest first.
func (s *Store) ActiveLeases(ctx context.Context, tenantID string) ([]property.Lease, error) {
	var out []property.Lease
	err := s.tx(ctx, tenantID, "active leases", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+leaseCols+` FROM property_leases l
			WHERE l.tenant_id = $1::uuid AND l.status = 'active' ORDER BY l.created_at, l.id`, tenantID)
		if err != nil {
			return err
		}
		out, err = collect(rows, scanLease)
		return err
	})
	return out, err
}

// lockLease reads a lease's unit and status under FOR UPDATE.
func lockLease(ctx context.Context, tx pgx.Tx, tenantID, leaseID string) (unitID string, status property.LeaseStatus, err error) {
	var st string
	err = tx.QueryRow(ctx, `SELECT unit_id::text, status FROM property_leases WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`,
		leaseID, tenantID).Scan(&unitID, &st)
	return unitID, property.LeaseStatus(st), one(err)
}

// ActivateLease implements propsvc.Store: a draft lease becomes active and
// its unit occupied, in one transaction.
func (s *Store) ActivateLease(ctx context.Context, tenantID, leaseID string) error {
	if !uuidsOK(leaseID) {
		return ErrInvalid
	}
	return s.tx(ctx, tenantID, "activate lease", func(ctx context.Context, tx pgx.Tx) error {
		unitID, status, err := lockLease(ctx, tx, tenantID, leaseID)
		if err != nil {
			return err
		}
		if status != property.Draft {
			return propsvc.ErrConflict
		}
		if _, err := tx.Exec(ctx, `UPDATE property_leases SET status = 'active' WHERE id = $1::uuid AND tenant_id = $2::uuid`, leaseID, tenantID); err != nil {
			if sqlState(err) == uniqueViolation {
				return propsvc.ErrConflict
			}
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE property_units SET status = 'occupied' WHERE id = $1::uuid AND tenant_id = $2::uuid`, unitID, tenantID)
		return err
	})
}

// EndLease implements propsvc.Store: the lease ends on the given date, and an
// active lease's unit becomes vacant, in one transaction.
func (s *Store) EndLease(ctx context.Context, tenantID, leaseID string, on time.Time) error {
	if !uuidsOK(leaseID) {
		return ErrInvalid
	}
	return s.tx(ctx, tenantID, "end lease", func(ctx context.Context, tx pgx.Tx) error {
		unitID, status, err := lockLease(ctx, tx, tenantID, leaseID)
		if err != nil {
			return err
		}
		if status == property.Ended {
			return propsvc.ErrConflict
		}
		if _, err := tx.Exec(ctx, `UPDATE property_leases SET status = 'ended', ended_on = $3 WHERE id = $1::uuid AND tenant_id = $2::uuid`,
			leaseID, tenantID, on.UTC()); err != nil {
			return err
		}
		if status != property.Active {
			return nil
		}
		_, err = tx.Exec(ctx, `UPDATE property_units SET status = 'vacant' WHERE id = $1::uuid AND tenant_id = $2::uuid`, unitID, tenantID)
		return err
	})
}
