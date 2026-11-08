// Package pgtenants is the PostgreSQL tenants.Store for newmill-platform. It
// reads and saves one clinic's security switches in the tenants table, always
// inside tenancy.WithTenant so the transaction carries the clinic's
// app.tenant_id, and always with bound parameters.
//
// A tenant id that is not a lower-case canonical uuid is refused with
// tenants.ErrInvalidID before a transaction is opened. Switches are decoded
// with switches.Set's own JSON decoding: a stored value that does not decode
// is an error, never defaults.
package pgtenants

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/switches"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/tenants"
)

type Store struct {
	pool tenancy.Pool
}

var _ tenants.Store = (*Store)(nil)

func New(pool tenancy.Pool) *Store {
	return &Store{pool: pool}
}

const (
	getTenantSQL = `SELECT id::text, hipaa_covered, switches
		FROM tenants
		WHERE id = $1`

	updateSwitchesSQL = `UPDATE tenants SET switches = $1::jsonb WHERE id = $2`
)

func (s *Store) Get(ctx context.Context, tenantID string) (switches.Tenant, error) {
	id, ok := parseCanonicalUUID(tenantID)
	if !ok {
		return switches.Tenant{}, tenants.ErrInvalidID
	}

	var out switches.Tenant
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var raw []byte
		err := tx.QueryRow(ctx, getTenantSQL, id).Scan(&out.ID, &out.HIPAACovered, &raw)
		switch {
		case err == nil:
		case errors.Is(err, pgx.ErrNoRows):
			return tenants.ErrNotFound
		default:
			return fmt.Errorf("pgtenants: get tenant: %w", err)
		}
		// Set's own decoder decides what a stored switches value means. A
		// value it rejects is an error: a tenant is never served defaults
		// for a row the database already holds.
		var set switches.Set
		if err := json.Unmarshal(raw, &set); err != nil {
			return fmt.Errorf("pgtenants: decode switches: %w", err)
		}
		out.Switches = set
		return nil
	})
	if err != nil {
		return switches.Tenant{}, err
	}
	return out, nil
}

func (s *Store) SaveSwitches(ctx context.Context, tenantID string, set switches.Set) error {
	id, ok := parseCanonicalUUID(tenantID)
	if !ok {
		return tenants.ErrInvalidID
	}
	raw, err := json.Marshal(set)
	if err != nil {
		return fmt.Errorf("pgtenants: encode switches: %w", err)
	}

	return tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, updateSwitchesSQL, string(raw), id)
		if err != nil {
			return fmt.Errorf("pgtenants: save switches: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return tenants.ErrNotFound
		}
		return nil
	})
}

func parseCanonicalUUID(s string) ([16]byte, bool) {
	var b [16]byte
	if len(s) != 36 {
		return b, false
	}
	digits := 0
	var high byte
	for i := 0; i < len(s); i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if s[i] != '-' {
				return [16]byte{}, false
			}
			continue
		}
		v, ok := hexDigit(s[i])
		if !ok {
			return [16]byte{}, false
		}
		if digits%2 == 0 {
			high = v << 4
		} else {
			b[digits/2] = high | v
		}
		digits++
	}
	return b, true
}

func hexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	}
	return 0, false
}
