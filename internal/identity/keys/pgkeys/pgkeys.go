// Package pgkeys implements keys.Store on PostgreSQL, over the user_keys
// table (core migration 0013).
//
// Every method checks its input before any query, runs inside
// tenancy.WithTenant for the clinic, filters by tenant_id as well as row
// level security, and passes values only as bind parameters. No row is ever
// deleted: Remove sets removed_at. Add takes a transaction advisory lock on
// the user, so two adds at once cannot both pass the five-key limit.
package pgkeys

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/identity/keys"
	"newmill-platform/internal/tenancy"
)

// Store is a keys.Store backed by the user_keys table.
type Store struct {
	pool tenancy.Pool
}

var _ keys.Store = (*Store)(nil)

// New returns a Store over pool.
func New(pool tenancy.Pool) *Store { return &Store{pool: pool} }

const (
	lockUserSQL = `SELECT pg_advisory_xact_lock(hashtext('user_keys:' || $1))`

	countActiveSQL = `SELECT count(*) FROM user_keys
		WHERE tenant_id = $1 AND user_id = $2 AND removed_at IS NULL`

	insertSQL = `INSERT INTO user_keys
		(id, tenant_id, user_id, credential_id, public_key, sign_count, aaguid,
		 backup_eligible, backup_state, name, created_at, last_used_at, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`

	listActiveSQL = `SELECT id::text, tenant_id::text, user_id::text, credential_id, public_key, sign_count, aaguid,
		backup_eligible, backup_state, name, created_at, last_used_at, synthetic
		FROM user_keys
		WHERE tenant_id = $1 AND user_id = $2 AND removed_at IS NULL
		ORDER BY created_at, id`

	markUsedSQL = `UPDATE user_keys SET sign_count = $3, last_used_at = $4
		WHERE tenant_id = $1 AND id = $2 AND removed_at IS NULL
		  AND (sign_count < $3 OR (sign_count = 0 AND $3 = 0))`

	existsActiveSQL = `SELECT EXISTS (SELECT 1 FROM user_keys
		WHERE tenant_id = $1 AND id = $2 AND removed_at IS NULL)`

	removeSQL = `UPDATE user_keys SET removed_at = $4
		WHERE tenant_id = $1 AND user_id = $2 AND id = $3 AND removed_at IS NULL`

	credentialUnique = "user_keys_tenant_credential_key"
	primaryKey       = "user_keys_pkey"
)

// Add implements keys.Store.
func (s *Store) Add(ctx context.Context, k keys.Key) error {
	k, err := keys.CheckKey(k)
	if err != nil {
		return err
	}
	var aaguid any
	if len(k.AAGUID) > 0 {
		aaguid = k.AAGUID
	}
	var lastUsed any
	if k.LastUsedAt != nil {
		lastUsed = *k.LastUsedAt
	}
	err = tenancy.WithTenant(ctx, s.pool, k.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, lockUserSQL, k.TenantID+":"+k.UserID); err != nil {
			return err
		}
		var active int
		if err := tx.QueryRow(ctx, countActiveSQL, k.TenantID, k.UserID).Scan(&active); err != nil {
			return err
		}
		if active >= keys.MaxActiveKeys {
			return keys.ErrTooManyKeys
		}
		_, err := tx.Exec(ctx, insertSQL,
			k.ID, k.TenantID, k.UserID, k.CredentialID, k.PublicKey, int64(k.SignCount), aaguid,
			k.BackupEligible, k.BackupState, k.Name, k.CreatedAt, lastUsed, k.Synthetic)
		return err
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, keys.ErrTooManyKeys):
		return err
	case isConstraint(err, "23505", credentialUnique), isConstraint(err, "23505", primaryKey):
		return keys.ErrDuplicate
	default:
		return fmt.Errorf("pgkeys: add key: %w", err)
	}
}

// ListActive implements keys.Store.
func (s *Store) ListActive(ctx context.Context, tenantID, userID string) ([]keys.Key, error) {
	if err := keys.CheckIDs(tenantID, userID); err != nil {
		return nil, err
	}
	var out []keys.Key
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, listActiveSQL, tenantID, userID)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = nil
		for rows.Next() {
			var (
				k     keys.Key
				count int64
			)
			if err := rows.Scan(&k.ID, &k.TenantID, &k.UserID, &k.CredentialID, &k.PublicKey, &count, &k.AAGUID,
				&k.BackupEligible, &k.BackupState, &k.Name, &k.CreatedAt, &k.LastUsedAt, &k.Synthetic); err != nil {
				return err
			}
			if count < 0 || count > int64(^uint32(0)) {
				return errors.New("pgkeys: stored sign count out of range")
			}
			k.SignCount = uint32(count)
			k.CreatedAt = k.CreatedAt.UTC()
			if k.LastUsedAt != nil {
				t := k.LastUsedAt.UTC()
				k.LastUsedAt = &t
			}
			out = append(out, k)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("pgkeys: list keys: %w", err)
	}
	return out, nil
}

// MarkUsed implements keys.Store. When no row changes it looks the key up in
// the same transaction: a missing or removed key is keys.ErrNotFound, a sign
// count that does not go up is keys.ErrInvalidKey.
func (s *Store) MarkUsed(ctx context.Context, tenantID, keyID string, signCount uint32, at time.Time) error {
	if err := keys.CheckIDs(tenantID, keyID); err != nil {
		return err
	}
	if at.IsZero() {
		return keys.ErrInvalidKey
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, markUsedSQL, tenantID, keyID, int64(signCount), at.UTC().Truncate(time.Microsecond))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			return nil
		}
		var exists bool
		if err := tx.QueryRow(ctx, existsActiveSQL, tenantID, keyID).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return keys.ErrInvalidKey
		}
		return keys.ErrNotFound
	})
	switch {
	case err == nil, errors.Is(err, keys.ErrInvalidKey), errors.Is(err, keys.ErrNotFound):
		return err
	default:
		return fmt.Errorf("pgkeys: mark key used: %w", err)
	}
}

// Remove implements keys.Store.
func (s *Store) Remove(ctx context.Context, tenantID, userID, keyID string, at time.Time) error {
	if err := keys.CheckIDs(tenantID, userID, keyID); err != nil {
		return err
	}
	if at.IsZero() {
		return keys.ErrInvalidKey
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, removeSQL, tenantID, userID, keyID, at.UTC().Truncate(time.Microsecond))
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return keys.ErrNotFound
		}
		return nil
	})
	switch {
	case err == nil, errors.Is(err, keys.ErrNotFound):
		return err
	default:
		return fmt.Errorf("pgkeys: remove key: %w", err)
	}
}

// isConstraint reports whether err is a PostgreSQL error with that SQLSTATE
// code on that constraint.
func isConstraint(err error, code, name string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code && pgErr.ConstraintName == name
}
