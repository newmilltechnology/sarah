package proppg

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
)

// AddVendorMember implements propsvc.Store. The user must be an enabled
// vendor-role user of the same tenant: the users key alone would take any
// tenant's user.
func (s *Store) AddVendorMember(ctx context.Context, tenantID, vendorID, userID, by string) error {
	if !uuidsOK(tenantID, vendorID, userID) || !optionalUUIDsOK(by) {
		return propsvc.ErrNotFound
	}
	return s.tx(ctx, tenantID, "add vendor member", func(ctx context.Context, tx pgx.Tx) error {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid AND tenant_id = $2::uuid
			AND disabled_at IS NULL AND role = 'vendor')`, userID, tenantID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return propsvc.ErrNotFound
		}
		_, err := tx.Exec(ctx, `INSERT INTO property_vendor_members (tenant_id, vendor_id, user_id, created_by, synthetic)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, true)`, tenantID, vendorID, userID, nullable(by))
		return classify(err)
	})
}

// RemoveVendorMember implements propsvc.Store.
func (s *Store) RemoveVendorMember(ctx context.Context, tenantID, userID string) error {
	if !uuidsOK(tenantID, userID) {
		return propsvc.ErrNotFound
	}
	return s.tx(ctx, tenantID, "remove vendor member", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE property_vendor_members SET removed_at = now()
			WHERE tenant_id = $1::uuid AND user_id = $2::uuid AND removed_at IS NULL`, tenantID, userID)
		if err == nil && tag.RowsAffected() == 0 {
			return propsvc.ErrNotFound
		}
		return err
	})
}

// VendorOf implements propsvc.Store.
func (s *Store) VendorOf(ctx context.Context, tenantID, userID string) (string, error) {
	if !uuidsOK(tenantID, userID) {
		return "", propsvc.ErrNotFound
	}
	var vendorID string
	err := s.tx(ctx, tenantID, "vendor of", func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT vendor_id::text FROM property_vendor_members
			WHERE tenant_id = $1::uuid AND user_id = $2::uuid AND removed_at IS NULL`, tenantID, userID).Scan(&vendorID)
		if errors.Is(err, pgx.ErrNoRows) {
			return propsvc.ErrNotFound
		}
		return err
	})
	return vendorID, err
}

// ListVendorMembers implements propsvc.Store.
func (s *Store) ListVendorMembers(ctx context.Context, tenantID, vendorID string) ([]string, error) {
	if !uuidsOK(tenantID, vendorID) {
		return nil, nil
	}
	var out []string
	err := s.tx(ctx, tenantID, "list vendor members", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT user_id::text FROM property_vendor_members
			WHERE tenant_id = $1::uuid AND vendor_id = $2::uuid AND removed_at IS NULL ORDER BY user_id`, tenantID, vendorID)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return out, err
}

// ListAssigned implements propsvc.Store.
func (s *Store) ListAssigned(ctx context.Context, tenantID string, who propsvc.Assignee) ([]property.Request, error) {
	col, id := "assignee_user_id", who.UserID
	if who.VendorID != "" {
		col, id = "assignee_vendor_id", who.VendorID
	}
	if !uuidsOK(tenantID, id) {
		return nil, nil
	}
	var out []property.Request
	err := s.tx(ctx, tenantID, "list assigned", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+requestCols+` FROM property_requests
			WHERE tenant_id = $1::uuid AND `+col+` = $2::uuid AND closed_at IS NULL AND status <> 'pending'
			ORDER BY created_at, id`, tenantID, id)
		if err != nil {
			return err
		}
		out, err = collect(rows, scanRequest)
		return err
	})
	return out, err
}
