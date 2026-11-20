// Package pgsettings implements settings.Store on PostgreSQL, over the
// clinic_settings table (core migration 0015), inside tenancy.WithTenant.
package pgsettings

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/tenancy"
)

// Store is a settings.Store backed by clinic_settings.
type Store struct{ pool tenancy.Pool }

var _ settings.Store = (*Store)(nil)

// New returns a Store over pool.
func New(pool tenancy.Pool) *Store { return &Store{pool: pool} }

// Values implements settings.Store.
func (s *Store) Values(ctx context.Context, tenantID string) (map[string]string, error) {
	if !ids.IsUUID(tenantID) {
		return nil, settings.ErrUnknown
	}
	out := map[string]string{}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT key, value FROM clinic_settings WHERE tenant_id = $1`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k, v string
			if err := rows.Scan(&k, &v); err != nil {
				return err
			}
			out[k] = v
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("pgsettings: read settings: %w", err)
	}
	return out, nil
}

// Put implements settings.Store.
func (s *Store) Put(ctx context.Context, tenantID, key, value, by string, at time.Time) error {
	if !ids.IsUUID(tenantID) {
		return settings.ErrUnknown
	}
	var byArg any
	if ids.IsUUID(by) {
		byArg = by
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO clinic_settings (tenant_id, key, value, updated_at, updated_by)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (tenant_id, key) DO UPDATE SET value = $3, updated_at = $4, updated_by = $5`,
			tenantID, key, value, at.UTC(), byArg)
		return err
	})
	if err != nil {
		return fmt.Errorf("pgsettings: save setting: %w", err)
	}
	return nil
}
