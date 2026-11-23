package taskspg

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/tasks"
	"newmill-platform/internal/modules/tasks/taskssvc"
)

const vendorCols = `id::text, tenant_id::text, name, trade, phone, email, archived_at IS NOT NULL, synthetic, created_at`

func scanVendor(row scanner) (tasks.Vendor, error) {
	var v tasks.Vendor
	if err := row.Scan(&v.ID, &v.TenantID, &v.Name, &v.Trade, &v.Phone, &v.Email, &v.Archived, &v.Synthetic, &v.CreatedAt); err != nil {
		return tasks.Vendor{}, err
	}
	v.CreatedAt = v.CreatedAt.UTC()
	return v, nil
}

// InsertVendor implements taskssvc.Store.
func (s *Store) InsertVendor(ctx context.Context, v tasks.Vendor, by string) error {
	if err := v.Validate(); err != nil {
		return err
	}
	if by != "" && !ids.IsUUID(by) {
		return ErrInvalid
	}
	return s.tx(ctx, v.TenantID, "insert vendor", func(ctx context.Context, tx pgx.Tx) error {
		var archived *time.Time
		if v.Archived {
			now := time.Now().UTC()
			archived = &now
		}
		_, err := tx.Exec(ctx, `INSERT INTO vendors (id, tenant_id, name, trade, phone, email, archived_at, created_by, synthetic, created_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8::uuid, $9, $10)`,
			v.ID, v.TenantID, v.Name, v.Trade, v.Phone, v.Email, archived, nullable(by), v.Synthetic, v.CreatedAt.UTC())
		return classify(err)
	})
}

// UpdateVendor implements taskssvc.Store. Archiving keeps the first time it
// was archived; un-archiving clears it.
func (s *Store) UpdateVendor(ctx context.Context, v tasks.Vendor) error {
	if err := v.Validate(); err != nil {
		return err
	}
	return s.tx(ctx, v.TenantID, "update vendor", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE vendors SET name = $3, trade = $4, phone = $5, email = $6,
			archived_at = CASE WHEN $7 THEN COALESCE(archived_at, now()) ELSE NULL END
			WHERE id = $1::uuid AND tenant_id = $2::uuid`, v.ID, v.TenantID, v.Name, v.Trade, v.Phone, v.Email, v.Archived)
		if err == nil && tag.RowsAffected() == 0 {
			return taskssvc.ErrNotFound
		}
		return classify(err)
	})
}

// GetVendor implements taskssvc.Store.
func (s *Store) GetVendor(ctx context.Context, tenantID, id string) (tasks.Vendor, error) {
	if !ids.IsUUID(id) {
		return tasks.Vendor{}, taskssvc.ErrNotFound
	}
	var v tasks.Vendor
	err := s.tx(ctx, tenantID, "get vendor", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		v, err = scanVendor(tx.QueryRow(ctx, `SELECT `+vendorCols+` FROM vendors WHERE id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID))
		return one(err)
	})
	return v, err
}

// ListVendors implements taskssvc.Store.
func (s *Store) ListVendors(ctx context.Context, tenantID string) ([]tasks.Vendor, error) {
	var out []tasks.Vendor
	err := s.tx(ctx, tenantID, "list vendors", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+vendorCols+` FROM vendors WHERE tenant_id = $1::uuid ORDER BY name, id`, tenantID)
		if err != nil {
			return err
		}
		out, err = collect(rows, scanVendor)
		return err
	})
	return out, err
}

// AddVendorMember implements taskssvc.Store. The user must be an enabled
// vendor-role user of the same tenant.
func (s *Store) AddVendorMember(ctx context.Context, tenantID, vendorID, userID, by string) error {
	if !ids.IsUUID(vendorID) || !ids.IsUUID(userID) || by != "" && !ids.IsUUID(by) {
		return taskssvc.ErrNotFound
	}
	return s.tx(ctx, tenantID, "add vendor member", func(ctx context.Context, tx pgx.Tx) error {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid AND tenant_id = $2::uuid
			AND disabled_at IS NULL AND role = 'vendor')`, userID, tenantID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return taskssvc.ErrNotFound
		}
		_, err := tx.Exec(ctx, `INSERT INTO vendor_members (tenant_id, vendor_id, user_id, created_by, synthetic)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, true)`, tenantID, vendorID, userID, nullable(by))
		return classify(err)
	})
}

// RemoveVendorMember implements taskssvc.Store.
func (s *Store) RemoveVendorMember(ctx context.Context, tenantID, userID string) error {
	if !ids.IsUUID(userID) {
		return taskssvc.ErrNotFound
	}
	return s.tx(ctx, tenantID, "remove vendor member", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE vendor_members SET removed_at = now()
			WHERE tenant_id = $1::uuid AND user_id = $2::uuid AND removed_at IS NULL`, tenantID, userID)
		if err == nil && tag.RowsAffected() == 0 {
			return taskssvc.ErrNotFound
		}
		return err
	})
}

// VendorOf implements taskssvc.Store.
func (s *Store) VendorOf(ctx context.Context, tenantID, userID string) (string, error) {
	if !ids.IsUUID(userID) {
		return "", taskssvc.ErrNotFound
	}
	var vendorID string
	err := s.tx(ctx, tenantID, "vendor of", func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT vendor_id::text FROM vendor_members
			WHERE tenant_id = $1::uuid AND user_id = $2::uuid AND removed_at IS NULL`, tenantID, userID).Scan(&vendorID)
		if errors.Is(err, pgx.ErrNoRows) {
			return taskssvc.ErrNotFound
		}
		return err
	})
	return vendorID, err
}

// ListVendorMembers implements taskssvc.Store.
func (s *Store) ListVendorMembers(ctx context.Context, tenantID, vendorID string) ([]string, error) {
	if !ids.IsUUID(vendorID) {
		return nil, taskssvc.ErrNotFound
	}
	var out []string
	err := s.tx(ctx, tenantID, "list vendor members", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT user_id::text FROM vendor_members
			WHERE tenant_id = $1::uuid AND vendor_id = $2::uuid AND removed_at IS NULL ORDER BY user_id`, tenantID, vendorID)
		if err != nil {
			return err
		}
		out, err = collect(rows, func(r scanner) (string, error) {
			var id string
			return id, r.Scan(&id)
		})
		return err
	})
	return out, err
}
