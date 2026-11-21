package proppg

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
)

const depositCols = `id::text, tenant_id::text, lease_id::text, description, amount_cents, currency, voided, synthetic, created_at`

func scanDeposit(row scanner) (property.DepositItem, error) {
	var d property.DepositItem
	if err := row.Scan(&d.ID, &d.TenantID, &d.LeaseID, &d.Description, &d.Amount.Cents, &d.Amount.Currency, &d.Voided,
		&d.Synthetic, &d.CreatedAt); err != nil {
		return property.DepositItem{}, err
	}
	d.CreatedAt = d.CreatedAt.UTC()
	return d, nil
}

// settledLocked reports whether a lease's deposit is settled, locking the
// lease row so a settlement and an item change cannot cross.
func settledLocked(ctx context.Context, tx pgx.Tx, tenantID, leaseID string) (bool, error) {
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM property_leases WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`,
		leaseID, tenantID).Scan(&status); err != nil {
		return false, one(err)
	}
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM property_deposit_settlements WHERE tenant_id = $1::uuid AND lease_id = $2::uuid`,
		tenantID, leaseID).Scan(&n)
	return n > 0, err
}

// InsertDepositItem implements propsvc.Store.
func (s *Store) InsertDepositItem(ctx context.Context, d property.DepositItem, by string) error {
	if err := d.Validate(); err != nil {
		return err
	}
	if !optionalUUIDsOK(by) {
		return ErrInvalid
	}
	return s.tx(ctx, d.TenantID, "insert deposit item", func(ctx context.Context, tx pgx.Tx) error {
		settled, err := settledLocked(ctx, tx, d.TenantID, d.LeaseID)
		if err != nil {
			return err
		}
		if settled {
			return propsvc.ErrConflict
		}
		_, err = tx.Exec(ctx, `INSERT INTO property_deposit_items
			(id, tenant_id, lease_id, description, amount_cents, currency, created_by, synthetic, created_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7::uuid, $8, $9)`,
			d.ID, d.TenantID, d.LeaseID, d.Description, d.Amount.Cents, d.Amount.Currency, nullable(by), d.Synthetic, d.CreatedAt.UTC())
		return classify(err)
	})
}

// GetDepositItem implements propsvc.Store.
func (s *Store) GetDepositItem(ctx context.Context, tenantID, id string) (property.DepositItem, error) {
	if !uuidsOK(id) {
		return property.DepositItem{}, ErrInvalid
	}
	var d property.DepositItem
	err := s.tx(ctx, tenantID, "get deposit item", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		d, err = scanDeposit(tx.QueryRow(ctx, `SELECT `+depositCols+` FROM property_deposit_items WHERE id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID))
		return one(err)
	})
	return d, err
}

// VoidDepositItem implements propsvc.Store.
func (s *Store) VoidDepositItem(ctx context.Context, tenantID, id string) error {
	if !uuidsOK(id) {
		return ErrInvalid
	}
	return s.tx(ctx, tenantID, "void deposit item", func(ctx context.Context, tx pgx.Tx) error {
		var leaseID string
		var voided bool
		if err := tx.QueryRow(ctx, `SELECT lease_id::text, voided FROM property_deposit_items WHERE id = $1::uuid AND tenant_id = $2::uuid`,
			id, tenantID).Scan(&leaseID, &voided); err != nil {
			return one(err)
		}
		settled, err := settledLocked(ctx, tx, tenantID, leaseID)
		switch {
		case err != nil:
			return err
		case settled:
			return propsvc.ErrConflict
		}
		tag, err := tx.Exec(ctx, `UPDATE property_deposit_items SET voided = true WHERE id = $1::uuid AND tenant_id = $2::uuid AND NOT voided`, id, tenantID)
		if err == nil && tag.RowsAffected() == 0 {
			return propsvc.ErrAlreadyVoided
		}
		return err
	})
}

// DepositItems implements propsvc.Store.
func (s *Store) DepositItems(ctx context.Context, tenantID, leaseID string) ([]property.DepositItem, error) {
	if !uuidsOK(leaseID) {
		return nil, ErrInvalid
	}
	var out []property.DepositItem
	err := s.tx(ctx, tenantID, "deposit items", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+depositCols+` FROM property_deposit_items WHERE tenant_id = $1::uuid AND lease_id = $2::uuid
			ORDER BY created_at, id`, tenantID, leaseID)
		if err != nil {
			return err
		}
		out, err = collect(rows, scanDeposit)
		return err
	})
	return out, err
}

const settleCols = `id::text, tenant_id::text, lease_id::text, settled_on, held_cents, deductions_cents, currency,
	COALESCE(charge_id::text, ''), synthetic, created_at`

// DepositSettlement implements propsvc.Store.
func (s *Store) DepositSettlement(ctx context.Context, tenantID, leaseID string) (property.DepositSettlement, bool, error) {
	if !uuidsOK(leaseID) {
		return property.DepositSettlement{}, false, ErrInvalid
	}
	var st property.DepositSettlement
	found := false
	err := s.tx(ctx, tenantID, "deposit settlement", func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT `+settleCols+` FROM property_deposit_settlements WHERE tenant_id = $1::uuid AND lease_id = $2::uuid`,
			tenantID, leaseID).Scan(&st.ID, &st.TenantID, &st.LeaseID, &st.SettledOn, &st.Held.Cents, &st.Deductions.Cents,
			&st.Held.Currency, &st.ChargeID, &st.Synthetic, &st.CreatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		found = err == nil
		return err
	})
	if err != nil || !found {
		return property.DepositSettlement{}, false, err
	}
	st.Deductions.Currency, st.SettledOn, st.CreatedAt = st.Held.Currency, st.SettledOn.UTC(), st.CreatedAt.UTC()
	return st, true, nil
}

// SettleDeposit implements propsvc.Store.
func (s *Store) SettleDeposit(ctx context.Context, st property.DepositSettlement, adj *property.Charge, by string) error {
	if err := st.Validate(); err != nil {
		return err
	}
	if !optionalUUIDsOK(by) || (adj == nil) != (st.ChargeID == "") ||
		adj != nil && (adj.Validate() != nil || adj.ID != st.ChargeID || adj.LeaseID != st.LeaseID || adj.TenantID != st.TenantID) {
		return ErrInvalid
	}
	return s.tx(ctx, st.TenantID, "settle deposit", func(ctx context.Context, tx pgx.Tx) error {
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM property_leases WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`,
			st.LeaseID, st.TenantID).Scan(&status); err != nil {
			return one(err)
		}
		var held, deductions, settled int64
		if err := tx.QueryRow(ctx, `SELECT
			(SELECT COALESCE(sum(amount_cents), 0) FROM property_charges WHERE tenant_id = $1::uuid AND lease_id = $2::uuid AND kind = 'deposit' AND voided_at IS NULL),
			(SELECT COALESCE(sum(amount_cents), 0) FROM property_deposit_items WHERE tenant_id = $1::uuid AND lease_id = $2::uuid AND NOT voided),
			(SELECT count(*) FROM property_deposit_settlements WHERE tenant_id = $1::uuid AND lease_id = $2::uuid)`,
			st.TenantID, st.LeaseID).Scan(&held, &deductions, &settled); err != nil {
			return err
		}
		if status != string(property.Ended) || settled > 0 || held != st.Held.Cents || deductions != st.Deductions.Cents {
			return propsvc.ErrConflict
		}
		if adj != nil {
			if _, err := tx.Exec(ctx, `INSERT INTO property_charges
				(id, tenant_id, lease_id, kind, period, amount_cents, currency, due_on, created_by, synthetic, created_at)
				VALUES ($1::uuid, $2::uuid, $3::uuid, $4, NULL, $5, $6, $7, $8::uuid, $9, $10)`,
				adj.ID, adj.TenantID, adj.LeaseID, string(adj.Kind), adj.Amount.Cents, adj.Amount.Currency, adj.DueOn,
				nullable(by), adj.Synthetic, adj.CreatedAt.UTC()); err != nil {
				return classify(err)
			}
		}
		_, err := tx.Exec(ctx, `INSERT INTO property_deposit_settlements
			(id, tenant_id, lease_id, settled_on, held_cents, deductions_cents, currency, charge_id, created_by, synthetic, created_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8::uuid, $9::uuid, $10, $11)`,
			st.ID, st.TenantID, st.LeaseID, st.SettledOn, st.Held.Cents, st.Deductions.Cents, st.Held.Currency,
			nullable(st.ChargeID), nullable(by), st.Synthetic, st.CreatedAt.UTC())
		return classify(err)
	})
}
