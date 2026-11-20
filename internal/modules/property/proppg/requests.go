package proppg

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
)

const requestCols = `id::text, tenant_id::text, unit_id::text, COALESCE(resident_id::text, ''), category, priority, summary, details,
	status, scheduled_for, closed_at, synthetic, created_at, updated_at`

func scanRequest(row scanner) (property.Request, error) {
	var r property.Request
	var category, priority, status string
	var scheduled, closed *time.Time
	if err := row.Scan(&r.ID, &r.TenantID, &r.UnitID, &r.ResidentID, &category, &priority, &r.Summary, &r.Details,
		&status, &scheduled, &closed, &r.Synthetic, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return property.Request{}, err
	}
	r.Category, r.Priority, r.Status = property.Category(category), property.Priority(priority), property.RequestStatus(status)
	r.ScheduledFor, r.ClosedAt = utcPtr(scheduled), utcPtr(closed)
	r.CreatedAt, r.UpdatedAt = r.CreatedAt.UTC(), r.UpdatedAt.UTC()
	return r, nil
}

// InsertRequest implements propsvc.Store.
func (s *Store) InsertRequest(ctx context.Context, r property.Request, by string) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if !optionalUUIDsOK(by, r.ResidentID) {
		return ErrInvalid
	}
	return s.tx(ctx, r.TenantID, "insert request", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO property_requests
			(id, tenant_id, unit_id, resident_id, category, priority, summary, details, status, scheduled_for, closed_at,
			 created_by, synthetic, created_at, updated_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, $9, $10, $11, $12::uuid, $13, $14, $15)`,
			r.ID, r.TenantID, r.UnitID, nullable(r.ResidentID), string(r.Category), string(r.Priority), r.Summary, r.Details,
			string(r.Status), r.ScheduledFor, r.ClosedAt, nullable(by), r.Synthetic, r.CreatedAt.UTC(), r.UpdatedAt.UTC())
		return classify(err)
	})
}

// GetRequest implements propsvc.Store.
func (s *Store) GetRequest(ctx context.Context, tenantID, id string) (property.Request, error) {
	if !uuidsOK(id) {
		return property.Request{}, ErrInvalid
	}
	var r property.Request
	err := s.tx(ctx, tenantID, "get request", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		r, err = scanRequest(tx.QueryRow(ctx, `SELECT `+requestCols+` FROM property_requests WHERE id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID))
		return one(err)
	})
	return r, err
}

// UpdateRequest implements propsvc.Store. It writes the status, priority,
// schedule, close time and details only when the stored status is still
// from; otherwise it is a conflict.
func (s *Store) UpdateRequest(ctx context.Context, r property.Request, from property.RequestStatus) error {
	if err := r.Validate(); err != nil {
		return err
	}
	return s.tx(ctx, r.TenantID, "update request", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE property_requests SET status = $4, priority = $5, scheduled_for = $6, closed_at = $7,
			details = $8, updated_at = $9
			WHERE id = $1::uuid AND tenant_id = $2::uuid AND status = $3`,
			r.ID, r.TenantID, string(from), string(r.Status), string(r.Priority), r.ScheduledFor, r.ClosedAt, r.Details, r.UpdatedAt.UTC())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			return nil
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM property_requests WHERE id = $1::uuid AND tenant_id = $2::uuid)`,
			r.ID, r.TenantID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return propsvc.ErrNotFound
		}
		return propsvc.ErrConflict
	})
}

// ListRequests implements propsvc.Store, newest first.
func (s *Store) ListRequests(ctx context.Context, tenantID string, openOnly bool) ([]property.Request, error) {
	var out []property.Request
	err := s.tx(ctx, tenantID, "list requests", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+requestCols+` FROM property_requests
			WHERE tenant_id = $1::uuid AND (NOT $2 OR status NOT IN ('done', 'cancelled'))
			ORDER BY created_at DESC, id DESC`, tenantID, openOnly)
		if err != nil {
			return err
		}
		out, err = collect(rows, scanRequest)
		return err
	})
	return out, err
}
