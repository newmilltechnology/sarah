// Package proppg implements propsvc.Store on PostgreSQL over the property
// module's tables (migrations 10001-10006).
//
// Every operation runs inside tenancy.WithTenant, so row level security
// scopes the transaction to the tenant, and every value is bound as a
// parameter. Ids that are not canonical uuids are refused before the
// database. Database errors come back as a fixed message with at most the
// SQLSTATE code, never the server's detail text. Document bytes are sealed
// with the core field key (internal/fieldcrypt) before they are written, and
// bound to their row by the additional data. Nothing here deletes a row.
package proppg

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
	"newmill-platform/internal/tenancy"
)

// Errors New and the store return before the database.
var (
	ErrMissingPool = errors.New("proppg: missing pool")
	ErrBadKey      = errors.New("proppg: field key must be 32 bytes")
	ErrInvalid     = errors.New("proppg: invalid value")
)

// Store is a propsvc.Store backed by PostgreSQL.
type Store struct {
	pool     tenancy.Pool
	fieldKey []byte
}

var _ propsvc.Store = (*Store)(nil)

// New returns a Store over pool, sealing documents with fieldKey.
func New(pool tenancy.Pool, fieldKey []byte) (*Store, error) {
	if pool == nil {
		return nil, ErrMissingPool
	}
	if len(fieldKey) != 32 {
		return nil, ErrBadKey
	}
	return &Store{pool: pool, fieldKey: append([]byte(nil), fieldKey...)}, nil
}

// dbErr is a fixed operation message plus the SQLSTATE code when there was
// one. It holds no original error, so server detail can never ride along.
type dbErr struct {
	operation string
	code      string
}

func (e dbErr) Error() string {
	if e.code == "" {
		return "proppg: " + e.operation
	}
	return fmt.Sprintf("proppg: %s (SQLSTATE %s)", e.operation, e.code)
}

const (
	uniqueViolation     = "23505"
	foreignKeyViolation = "23503"
)

func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// constraint names the constraint a database error broke, or "".
func constraint(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.ConstraintName
	}
	return ""
}

// final passes through the store's sentinels, tenancy's invalid tenant
// error, field errors and dbErr, and turns anything else into a dbErr.
func final(operation string, err error) error {
	if err == nil {
		return nil
	}
	for _, keep := range []error{tenancy.ErrInvalidTenantID, ErrInvalid, propsvc.ErrNotFound, propsvc.ErrDuplicate,
		propsvc.ErrConflict, propsvc.ErrAlreadyVoided, propsvc.ErrNotPending, propsvc.ErrRefundTooLarge, propsvc.ErrNotRefundable} {
		if errors.Is(err, keep) {
			return err
		}
	}
	if _, ok := property.IsFieldError(err); ok {
		return err
	}
	if _, ok := err.(dbErr); ok {
		return err
	}
	return dbErr{operation: operation, code: sqlState(err)}
}

// classify maps a write's constraint errors: a unique violation is a
// duplicate, a foreign key violation a missing parent.
func classify(err error) error {
	switch sqlState(err) {
	case uniqueViolation:
		return propsvc.ErrDuplicate
	case foreignKeyViolation:
		return propsvc.ErrNotFound
	}
	return err
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func uuidsOK(vals ...string) bool {
	for _, v := range vals {
		if !ids.IsUUID(v) {
			return false
		}
	}
	return true
}

func optionalUUIDsOK(vals ...string) bool {
	for _, v := range vals {
		if v != "" && !ids.IsUUID(v) {
			return false
		}
	}
	return true
}

type scanner interface {
	Scan(dest ...any) error
}

// tx runs fn in a tenant-scoped transaction and maps its error.
func (s *Store) tx(ctx context.Context, tenantID, operation string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	if !ids.IsUUID(tenantID) {
		return ErrInvalid
	}
	return final(operation, tenancy.WithTenant(ctx, s.pool, tenantID, fn))
}

// one turns no rows into ErrNotFound.
func one(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return propsvc.ErrNotFound
	}
	return err
}

// collect reads every row with scan.
func collect[T any](rows pgx.Rows, scan func(scanner) (T, error)) ([]T, error) {
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
