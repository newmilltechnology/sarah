// Package profilespg is profiles.Store on PostgreSQL, over clinical_profiles
// (migration 18004). Every call runs inside tenancy.WithTenant and binds
// tenant_id as well; every value is a parameter. A database error comes back
// as a fixed message that carries no value.
package profilespg

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/clinical/profiles"
	"newmill-platform/internal/tenancy"
)

// Store is a profiles.Store over PostgreSQL.
type Store struct{ pool tenancy.Pool }

var _ profiles.Store = (*Store)(nil)

// New returns a Store over pool.
func New(pool tenancy.Pool) (*Store, error) {
	if pool == nil {
		return nil, errors.New("profilespg: missing pool")
	}
	return &Store{pool: pool}, nil
}

const (
	getSQL = `SELECT insurer_sex, synthetic, created_at, updated_at FROM clinical_profiles
		WHERE tenant_id = $1 AND customer_ref = $2`
	upsertSQL = `INSERT INTO clinical_profiles (tenant_id, customer_ref, insurer_sex, synthetic, created_at, updated_at)
		VALUES ($1, $2, $3, true, $4, $4)
		ON CONFLICT (tenant_id, customer_ref) DO UPDATE SET insurer_sex = EXCLUDED.insurer_sex, updated_at = EXCLUDED.updated_at`
)

// Get implements profiles.Store.
func (s *Store) Get(ctx context.Context, tenantID, customerRef string) (profiles.Profile, bool, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(customerRef) {
		return profiles.Profile{}, false, nil
	}
	p := profiles.Profile{TenantID: tenantID, CustomerRef: customerRef}
	found := false
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, getSQL, tenantID, customerRef).Scan(&p.InsurerSex, &p.Synthetic, &p.CreatedAt, &p.UpdatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return errors.New("profilespg: read profile")
		}
		found = true
		return nil
	})
	if err != nil {
		return profiles.Profile{}, false, errors.New("profilespg: read profile")
	}
	return p, found, nil
}

// Upsert implements profiles.Store. It refuses a profile that is not
// synthetic or holds an unknown insurer sex before touching the database.
func (s *Store) Upsert(ctx context.Context, p profiles.Profile) error {
	if !p.Synthetic || !profiles.ValidSex(p.InsurerSex) || !ids.IsUUID(p.TenantID) || !ids.IsUUID(p.CustomerRef) {
		return profiles.ErrInvalid
	}
	err := tenancy.WithTenant(ctx, s.pool, p.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, upsertSQL, p.TenantID, p.CustomerRef, p.InsurerSex, p.UpdatedAt)
		return err
	})
	if err != nil {
		return errors.New("profilespg: write profile")
	}
	return nil
}
