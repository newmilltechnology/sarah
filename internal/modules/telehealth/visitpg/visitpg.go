// Package visitpg implements visitsvc.Store on PostgreSQL over the telehealth
// module's two tables, telehealth_visits and telehealth_join_tokens.
//
// Every operation runs inside tenancy.WithTenant, so row level security scopes
// the transaction to the tenant; every value is bound as a parameter. An id
// that is not a canonical uuid is not found, without touching the database.
// Only synthetic rows are written. Nothing is ever deleted. Errors are fixed
// messages with at most a SQLSTATE code: never a value, and never a token
// hash.
package visitpg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/telehealth"
	"newmill-platform/internal/modules/telehealth/visitsvc"
	"newmill-platform/internal/tenancy"
)

// ErrMissingPool is returned by New for a nil pool.
var ErrMissingPool = errors.New("visitpg: missing pool")

// ErrInvalid is a visit or token with a malformed id or field.
var ErrInvalid = errors.New("visitpg: invalid record")

// Store is a visitsvc.Store over PostgreSQL.
type Store struct {
	pool tenancy.Pool
}

var _ visitsvc.Store = (*Store)(nil)

// New returns a Store over pool.
func New(pool tenancy.Pool) (*Store, error) {
	if pool == nil {
		return nil, ErrMissingPool
	}
	return &Store{pool: pool}, nil
}

type dbError struct{ op, code string }

func (e dbError) Error() string {
	if e.code == "" {
		return "visitpg: " + e.op
	}
	return fmt.Sprintf("visitpg: %s (SQLSTATE %s)", e.op, e.code)
}

// fixed turns any error into a fixed message, keeping only a SQLSTATE code.
func fixed(op string, err error) error {
	if errors.Is(err, tenancy.ErrInvalidTenantID) {
		return dbError{op: op}
	}
	if e, ok := err.(dbError); ok {
		return e
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return dbError{op: op, code: pgErr.Code}
	}
	return dbError{op: op}
}

const uniqueViolation = "23505"

const visitCols = `id::text, tenant_id::text, appointment_id::text, clinician_id::text, provider,
	coalesce(provider_room, ''), status, opened_at, ended_at, synthetic, created_at, updated_at`

const (
	getVisitSQL  = `SELECT ` + visitCols + ` FROM telehealth_visits WHERE id = $1::uuid AND tenant_id = $2::uuid`
	liveVisitSQL = `SELECT ` + visitCols + ` FROM telehealth_visits
		WHERE tenant_id = $1::uuid AND appointment_id = $2::uuid AND status IN ('scheduled', 'waiting', 'in_progress')`
	insertVisitSQL = `INSERT INTO telehealth_visits
		(id, tenant_id, appointment_id, clinician_id, provider, provider_room, status, opened_at, ended_at, synthetic, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, nullif($6, ''), $7, $8, $9, $10, $11, $12)`
	updateVisitSQL = `UPDATE telehealth_visits SET status = $3, opened_at = $4, ended_at = $5, updated_at = $6
		WHERE id = $1::uuid AND tenant_id = $2::uuid`
	insertTokenSQL = `INSERT INTO telehealth_join_tokens
		(id, tenant_id, visit_id, role, token_hash, expires_at, used_at, synthetic)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8)`
	tokenByHashSQL = `SELECT id::text, tenant_id::text, visit_id::text, role, token_hash, expires_at, used_at, synthetic
		FROM telehealth_join_tokens WHERE tenant_id = $1::uuid AND token_hash = $2`
	useTokenSQL = `UPDATE telehealth_join_tokens SET used_at = $3
		WHERE id = $1::uuid AND tenant_id = $2::uuid AND used_at IS NULL`
)

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func scanVisit(row pgx.Row) (telehealth.Visit, error) {
	var v telehealth.Visit
	var status string
	err := row.Scan(&v.ID, &v.TenantID, &v.AppointmentID, &v.ClinicianID, &v.Provider, &v.ProviderRoom,
		&status, &v.OpenedAt, &v.EndedAt, &v.Synthetic, &v.CreatedAt, &v.UpdatedAt)
	v.Status = telehealth.Status(status)
	v.OpenedAt, v.EndedAt = utcPtr(v.OpenedAt), utcPtr(v.EndedAt)
	v.CreatedAt, v.UpdatedAt = v.CreatedAt.UTC(), v.UpdatedAt.UTC()
	return v, err
}

func (s *Store) readVisit(ctx context.Context, tenantID, op, sql string, args ...any) (telehealth.Visit, bool, error) {
	var v telehealth.Visit
	found := false
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		got, err := scanVisit(tx.QueryRow(ctx, sql, args...))
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return nil
		case err != nil:
			return err
		}
		v, found = got, true
		return nil
	})
	if err != nil {
		return telehealth.Visit{}, false, fixed(op, err)
	}
	return v, found, nil
}

// GetVisit implements visitsvc.Store.
func (s *Store) GetVisit(ctx context.Context, tenantID, visitID string) (telehealth.Visit, bool, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(visitID) {
		return telehealth.Visit{}, false, nil
	}
	return s.readVisit(ctx, tenantID, "read visit", getVisitSQL, visitID, tenantID)
}

// LiveVisit implements visitsvc.Store.
func (s *Store) LiveVisit(ctx context.Context, tenantID, apptID string) (telehealth.Visit, bool, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(apptID) {
		return telehealth.Visit{}, false, nil
	}
	return s.readVisit(ctx, tenantID, "read live visit", liveVisitSQL, tenantID, apptID)
}

func validVisit(v telehealth.Visit) bool {
	return v.Synthetic && ids.IsUUID(v.ID) && ids.IsUUID(v.TenantID) && ids.IsUUID(v.AppointmentID) && ids.IsUUID(v.ClinicianID)
}

// CreateVisit implements visitsvc.Store: the visit and its tokens in one
// transaction. The live-visit index refusing the insert is
// visitsvc.ErrLiveVisitExists.
func (s *Store) CreateVisit(ctx context.Context, v telehealth.Visit, tokens []telehealth.JoinToken) error {
	if !v.Synthetic {
		return visitsvc.ErrNotSynthetic
	}
	if !validVisit(v) {
		return ErrInvalid
	}
	for _, t := range tokens {
		if !t.Synthetic {
			return visitsvc.ErrNotSynthetic
		}
		if !ids.IsUUID(t.ID) || t.TenantID != v.TenantID || t.VisitID != v.ID {
			return ErrInvalid
		}
	}
	err := tenancy.WithTenant(ctx, s.pool, v.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, insertVisitSQL, v.ID, v.TenantID, v.AppointmentID, v.ClinicianID, v.Provider,
			v.ProviderRoom, string(v.Status), utcPtr(v.OpenedAt), utcPtr(v.EndedAt), v.Synthetic, v.CreatedAt.UTC(), v.UpdatedAt.UTC()); err != nil {
			return err
		}
		for _, t := range tokens {
			if _, err := tx.Exec(ctx, insertTokenSQL, t.ID, t.TenantID, t.VisitID, string(t.Role), t.Hash[:],
				t.ExpiresAt.UTC(), utcPtr(t.UsedAt), t.Synthetic); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation && pgErr.ConstraintName == "telehealth_visits_one_live" {
			return visitsvc.ErrLiveVisitExists
		}
		return fixed("create visit", err)
	}
	return nil
}

// UpdateVisit implements visitsvc.Store. It changes only the status and its
// times.
func (s *Store) UpdateVisit(ctx context.Context, v telehealth.Visit) error {
	if !v.Synthetic {
		return visitsvc.ErrNotSynthetic
	}
	if !ids.IsUUID(v.ID) || !ids.IsUUID(v.TenantID) {
		return ErrInvalid
	}
	n := int64(0)
	err := tenancy.WithTenant(ctx, s.pool, v.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, updateVisitSQL, v.ID, v.TenantID, string(v.Status), utcPtr(v.OpenedAt), utcPtr(v.EndedAt), v.UpdatedAt.UTC())
		n = tag.RowsAffected()
		return err
	})
	if err != nil {
		return fixed("update visit", err)
	}
	if n == 0 {
		return visitsvc.ErrStoreNotFound
	}
	return nil
}

// TokenByHash implements visitsvc.Store.
func (s *Store) TokenByHash(ctx context.Context, tenantID string, hash [32]byte) (telehealth.JoinToken, bool, error) {
	if !ids.IsUUID(tenantID) {
		return telehealth.JoinToken{}, false, nil
	}
	var t telehealth.JoinToken
	found := false
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var role string
		var h []byte
		err := tx.QueryRow(ctx, tokenByHashSQL, tenantID, hash[:]).Scan(&t.ID, &t.TenantID, &t.VisitID, &role, &h, &t.ExpiresAt, &t.UsedAt, &t.Synthetic)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return nil
		case err != nil:
			return err
		}
		if len(h) != 32 {
			return dbError{op: "read token"}
		}
		copy(t.Hash[:], h)
		t.Role = telehealth.Role(role)
		t.ExpiresAt, t.UsedAt = t.ExpiresAt.UTC(), utcPtr(t.UsedAt)
		found = true
		return nil
	})
	if err != nil {
		return telehealth.JoinToken{}, false, fixed("read token", err)
	}
	return t, found, nil
}

// UseToken implements visitsvc.Store: one conditional UPDATE, so of two joins
// racing on a token only one changes the row.
func (s *Store) UseToken(ctx context.Context, tenantID, tokenID string, at time.Time) (bool, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(tokenID) {
		return false, nil
	}
	n := int64(0)
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, useTokenSQL, tokenID, tenantID, at.UTC())
		n = tag.RowsAffected()
		return err
	})
	if err != nil {
		return false, fixed("use token", err)
	}
	return n == 1, nil
}
