package proppg

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
)

const mediaCols = `id::text, tenant_id::text, request_id::text, media, phase, latitude, longitude, accuracy_m,
	COALESCE(upload_id::text, ''), COALESCE(sha256, ''), COALESCE(size_bytes, 0), COALESCE(content_type, ''),
	received_at, created_by::text, synthetic, created_at, erased_at`

func scanMedia(row scanner) (property.Media, error) {
	var m property.Media
	var kind, phase string
	var lat, lon, acc *float64
	var received *time.Time
	if err := row.Scan(&m.ID, &m.TenantID, &m.RequestID, &kind, &phase, &lat, &lon, &acc, &m.UploadID, &m.SHA256, &m.Size,
		&m.ContentType, &received, &m.CreatedBy, &m.Synthetic, &m.CreatedAt, &m.ErasedAt); err != nil {
		return property.Media{}, err
	}
	m.Kind, m.Phase, m.CreatedAt = property.MediaKind(kind), property.Phase(phase), m.CreatedAt.UTC()
	if lat != nil && lon != nil {
		m.Location = &property.Location{Latitude: *lat, Longitude: *lon}
		if acc != nil {
			m.Location.AccuracyM = *acc
		}
	}
	if received != nil {
		at := received.UTC()
		m.ReceivedAt = &at
	}
	if m.ErasedAt != nil {
		at := m.ErasedAt.UTC()
		m.ErasedAt = &at
	}
	return m, nil
}

// InsertMedia implements propsvc.Store.
func (s *Store) InsertMedia(ctx context.Context, m property.Media) error {
	if err := m.Validate(); err != nil {
		return err
	}
	if m.Attached() {
		return propsvc.ErrConflict
	}
	var lat, lon, acc any
	if m.Location != nil {
		lat, lon, acc = m.Location.Latitude, m.Location.Longitude, m.Location.AccuracyM
	}
	return s.tx(ctx, m.TenantID, "insert media", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO property_request_media
			(id, tenant_id, request_id, media, phase, latitude, longitude, accuracy_m, created_by, synthetic, created_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9::uuid, $10, $11)`,
			m.ID, m.TenantID, m.RequestID, string(m.Kind), string(m.Phase), lat, lon, acc, m.CreatedBy, m.Synthetic, m.CreatedAt.UTC())
		return classify(err)
	})
}

// GetMedia implements propsvc.Store.
func (s *Store) GetMedia(ctx context.Context, tenantID, id string) (property.Media, error) {
	if !uuidsOK(tenantID, id) {
		return property.Media{}, propsvc.ErrNotFound
	}
	var m property.Media
	err := s.tx(ctx, tenantID, "get media", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		m, err = scanMedia(tx.QueryRow(ctx, `SELECT `+mediaCols+` FROM property_request_media
			WHERE id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID))
		if errors.Is(err, pgx.ErrNoRows) {
			return propsvc.ErrNotFound
		}
		return err
	})
	return m, err
}

// AttachMedia implements propsvc.Store.
func (s *Store) AttachMedia(ctx context.Context, m property.Media) error {
	if err := m.Validate(); err != nil {
		return err
	}
	if !m.Attached() {
		return propsvc.ErrConflict
	}
	return s.tx(ctx, m.TenantID, "attach media", func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE property_request_media
			SET upload_id = $3::uuid, sha256 = $4, size_bytes = $5, content_type = $6, received_at = $7
			WHERE id = $1::uuid AND tenant_id = $2::uuid AND upload_id IS NULL`,
			m.ID, m.TenantID, m.UploadID, m.SHA256, m.Size, m.ContentType, m.ReceivedAt.UTC())
		if err != nil {
			return classify(err)
		}
		if tag.RowsAffected() == 1 {
			return nil
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM property_request_media WHERE id = $1::uuid AND tenant_id = $2::uuid)`,
			m.ID, m.TenantID).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return propsvc.ErrConflict
		}
		return propsvc.ErrNotFound
	})
}

// ListMedia implements propsvc.Store.
func (s *Store) ListMedia(ctx context.Context, tenantID, requestID string) ([]property.Media, error) {
	if !uuidsOK(tenantID, requestID) {
		return nil, nil
	}
	var out []property.Media
	err := s.tx(ctx, tenantID, "list media", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+mediaCols+` FROM property_request_media
			WHERE tenant_id = $1::uuid AND request_id = $2::uuid ORDER BY created_at, id`, tenantID, requestID)
		if err != nil {
			return err
		}
		out, err = collect(rows, scanMedia)
		return err
	})
	return out, err
}
