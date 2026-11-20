package proppg

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
)

const vendorCols = `id::text, tenant_id::text, name, trade, phone, email, archived_at IS NOT NULL, synthetic, created_at`

func scanVendor(row scanner) (property.Vendor, error) {
	var v property.Vendor
	var trade string
	if err := row.Scan(&v.ID, &v.TenantID, &v.Name, &trade, &v.Phone, &v.Email, &v.Archived, &v.Synthetic, &v.CreatedAt); err != nil {
		return property.Vendor{}, err
	}
	v.Trade, v.CreatedAt = property.Category(trade), v.CreatedAt.UTC()
	return v, nil
}

// InsertVendor implements propsvc.Store.
func (s *Store) InsertVendor(ctx context.Context, v property.Vendor, by string) error {
	if err := v.Validate(); err != nil {
		return err
	}
	if !optionalUUIDsOK(by) {
		return ErrInvalid
	}
	var archived any
	if v.Archived {
		archived = v.CreatedAt.UTC()
	}
	return s.tx(ctx, v.TenantID, "insert vendor", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO property_vendors
			(id, tenant_id, name, trade, phone, email, archived_at, created_by, synthetic, created_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8::uuid, $9, $10)`,
			v.ID, v.TenantID, v.Name, string(v.Trade), v.Phone, v.Email, archived, nullable(by), v.Synthetic, v.CreatedAt.UTC())
		return classify(err)
	})
}

// UpdateVendor implements propsvc.Store.
func (s *Store) UpdateVendor(ctx context.Context, v property.Vendor) error {
	if err := v.Validate(); err != nil {
		return err
	}
	return s.tx(ctx, v.TenantID, "update vendor", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE property_vendors SET name = $3, trade = $4, phone = $5, email = $6,
			archived_at = CASE WHEN $7 THEN COALESCE(archived_at, $8) ELSE NULL END
			WHERE id = $1::uuid AND tenant_id = $2::uuid`,
			v.ID, v.TenantID, v.Name, string(v.Trade), v.Phone, v.Email, v.Archived, time.Now().UTC())
		if err == nil && tag.RowsAffected() == 0 {
			return propsvc.ErrNotFound
		}
		return err
	})
}

// GetVendor implements propsvc.Store.
func (s *Store) GetVendor(ctx context.Context, tenantID, id string) (property.Vendor, error) {
	if !uuidsOK(id) {
		return property.Vendor{}, ErrInvalid
	}
	var v property.Vendor
	err := s.tx(ctx, tenantID, "get vendor", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		v, err = scanVendor(tx.QueryRow(ctx, `SELECT `+vendorCols+` FROM property_vendors WHERE id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID))
		return one(err)
	})
	return v, err
}

// ListVendors implements propsvc.Store, by name.
func (s *Store) ListVendors(ctx context.Context, tenantID string) ([]property.Vendor, error) {
	var out []property.Vendor
	err := s.tx(ctx, tenantID, "list vendors", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+vendorCols+` FROM property_vendors WHERE tenant_id = $1::uuid ORDER BY name, id`, tenantID)
		if err != nil {
			return err
		}
		out, err = collect(rows, scanVendor)
		return err
	})
	return out, err
}
