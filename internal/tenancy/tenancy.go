package tenancy

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"
)

type Pool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

var ErrInvalidTenantID = errors.New("tenancy: tenant id is not a valid uuid")

const setTenantSQL = `SELECT set_config('app.tenant_id', $1, true)`

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// WithTenant runs fn inside a transaction whose app.tenant_id setting is tenantID,
// so row level security scopes every statement in fn to that tenant.
func WithTenant(ctx context.Context, pool Pool, tenantID string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	if !uuidRE.MatchString(tenantID) {
		return fmt.Errorf("%w: %q", ErrInvalidTenantID, tenantID)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tenancy: begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, setTenantSQL, tenantID); err != nil {
		return fmt.Errorf("tenancy: set app.tenant_id: %w", err)
	}
	if err := fn(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("tenancy: commit: %w", err)
	}
	return nil
}
