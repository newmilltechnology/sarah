// Package feepg implements feesvc.Store on PostgreSQL, over the tables of
// migrations 5001 to 5003 (fee_schedule, billing_identity,
// clinician_billing, client_self_pay).
//
// Every method checks its ids before any query, runs inside
// tenancy.WithTenant for the clinic, filters by tenant_id as well as row
// level security, and passes values only as bind parameters. Nothing is ever
// deleted. Each write saves its pending audit record (audit_outbox) in the
// same transaction, as pgcareteam does.
package feepg

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/feesvc"
	"newmill-platform/internal/tenancy"
)

// ErrBadID is returned before any query when an id is not a uuid.
var ErrBadID = errors.New("feepg: id is not a uuid")

// Store is a feesvc.Store backed by PostgreSQL.
type Store struct {
	pool      tenancy.Pool
	synthetic bool
}

var _ feesvc.Store = (*Store)(nil)

// New returns a Store over pool. synthetic is written on every row it saves:
// true for tests and demo clinics, false for a real clinic.
func New(pool tenancy.Pool, synthetic bool) *Store { return &Store{pool: pool, synthetic: synthetic} }

const (
	feeColumns = `id::text, tenant_id::text, COALESCE(appointment_type_id::text, ''), code, label, price_cents, default_units, active`

	listFeesSQL = `SELECT ` + feeColumns + ` FROM fee_schedule WHERE tenant_id = $1 ORDER BY code, id`

	feeByCodeSQL = `SELECT ` + feeColumns + ` FROM fee_schedule WHERE tenant_id = $1 AND code = $2 AND active`

	feeByTypeSQL = `SELECT ` + feeColumns + ` FROM fee_schedule WHERE tenant_id = $1 AND appointment_type_id = $2 AND active`

	insertFeeSQL = `INSERT INTO fee_schedule
		(id, tenant_id, appointment_type_id, code, label, price_cents, default_units, active, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`

	updateFeeSQL = `UPDATE fee_schedule SET appointment_type_id = $3, code = $4, label = $5, price_cents = $6,
		default_units = $7, active = $8, updated_at = now()
		WHERE tenant_id = $1 AND id = $2`

	identitySQL = `SELECT tenant_id::text, legal_name, npi, tin, address_line1, COALESCE(address_line2, ''), city,
		state, postal, COALESCE(phone, ''), default_pos
		FROM billing_identity WHERE tenant_id = $1`

	putIdentitySQL = `INSERT INTO billing_identity
		(tenant_id, legal_name, npi, tin, address_line1, address_line2, city, state, postal, phone, default_pos, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (tenant_id) DO UPDATE SET legal_name = EXCLUDED.legal_name, npi = EXCLUDED.npi,
			tin = EXCLUDED.tin, address_line1 = EXCLUDED.address_line1, address_line2 = EXCLUDED.address_line2,
			city = EXCLUDED.city, state = EXCLUDED.state, postal = EXCLUDED.postal, phone = EXCLUDED.phone,
			default_pos = EXCLUDED.default_pos, updated_at = now()`

	clinicianSQL = `SELECT tenant_id::text, user_id::text, npi, COALESCE(licence_type, ''), COALESCE(licence_state, ''),
		COALESCE(taxonomy, '')
		FROM clinician_billing WHERE tenant_id = $1 AND user_id = $2`

	putClinicianSQL = `INSERT INTO clinician_billing
		(tenant_id, user_id, npi, licence_type, licence_state, taxonomy, synthetic)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (tenant_id, user_id) DO UPDATE SET npi = EXCLUDED.npi, licence_type = EXCLUDED.licence_type,
			licence_state = EXCLUDED.licence_state, taxonomy = EXCLUDED.taxonomy, updated_at = now()`

	selfPaySQL = `SELECT self_pay FROM client_self_pay WHERE tenant_id = $1 AND client_ref = $2`

	putSelfPaySQL = `INSERT INTO client_self_pay (tenant_id, client_ref, self_pay, synthetic)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (tenant_id, client_ref) DO UPDATE SET self_pay = EXCLUDED.self_pay, updated_at = now()`
)

// Unique constraints that mean "another active entry" (migration 5001) or a
// reused id.
var duplicateConstraints = map[string]bool{
	"fee_schedule_one_active_code": true,
	"fee_schedule_one_active_type": true,
	"fee_schedule_pkey":            true,
}

func checkIDs(list ...string) error {
	for _, id := range list {
		if !ids.IsUUID(id) {
			return ErrBadID
		}
	}
	return nil
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func isDuplicate(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && duplicateConstraints[pgErr.ConstraintName]
}

func scanFee(row pgx.Row) (estimates.FeeEntry, error) {
	var f estimates.FeeEntry
	err := row.Scan(&f.ID, &f.TenantID, &f.AppointmentTypeID, &f.Code, &f.Label, &f.PriceCents, &f.DefaultUnits, &f.Active)
	return f, err
}

// ListFees implements feesvc.Store.
func (s *Store) ListFees(ctx context.Context, tenantID string) ([]estimates.FeeEntry, error) {
	if err := checkIDs(tenantID); err != nil {
		return nil, err
	}
	var out []estimates.FeeEntry
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, listFeesSQL, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = nil
		for rows.Next() {
			f, err := scanFee(rows)
			if err != nil {
				return err
			}
			out = append(out, f)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("feepg: list fees: %w", err)
	}
	return out, nil
}

// one runs a single-row read in the clinic's transaction; it reports false
// when there is no row.
func (s *Store) one(ctx context.Context, tenantID string, scan func(pgx.Row) error, sql string, args ...any) (bool, error) {
	found := false
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		err := scan(tx.QueryRow(ctx, sql, args...))
		if errors.Is(err, pgx.ErrNoRows) {
			found = false
			return nil
		}
		found = err == nil
		return err
	})
	return found, err
}

// GetFeeByCode implements feesvc.Store.
func (s *Store) GetFeeByCode(ctx context.Context, tenantID, code string) (estimates.FeeEntry, error) {
	if err := checkIDs(tenantID); err != nil {
		return estimates.FeeEntry{}, err
	}
	var f estimates.FeeEntry
	ok, err := s.one(ctx, tenantID, func(r pgx.Row) (err error) { f, err = scanFee(r); return }, feeByCodeSQL, tenantID, code)
	if err != nil {
		return estimates.FeeEntry{}, fmt.Errorf("feepg: get fee: %w", err)
	}
	if !ok {
		return estimates.FeeEntry{}, feesvc.ErrNotFound
	}
	return f, nil
}

// GetFeeByAppointmentType implements feesvc.Store.
func (s *Store) GetFeeByAppointmentType(ctx context.Context, tenantID, typeID string) (estimates.FeeEntry, bool, error) {
	if err := checkIDs(tenantID, typeID); err != nil {
		return estimates.FeeEntry{}, false, err
	}
	var f estimates.FeeEntry
	ok, err := s.one(ctx, tenantID, func(r pgx.Row) (err error) { f, err = scanFee(r); return }, feeByTypeSQL, tenantID, typeID)
	if err != nil {
		return estimates.FeeEntry{}, false, fmt.Errorf("feepg: get fee by appointment type: %w", err)
	}
	return f, ok, nil
}

// write runs fn and saves e in the same transaction.
func (s *Store) write(ctx context.Context, tenantID string, e audit.Event, fn func(context.Context, pgx.Tx) error) error {
	if e.TenantID != tenantID {
		return errors.New("feepg: audit event is for another clinic")
	}
	if _, _, err := pgstore.CheckOutboxEvent(e); err != nil {
		return err
	}
	return tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if err := fn(ctx, tx); err != nil {
			return err
		}
		return pgstore.EnqueueTx(ctx, tx, e, "")
	})
}

func feeArgs(f estimates.FeeEntry) []any {
	return []any{f.TenantID, f.ID, nilIfEmpty(f.AppointmentTypeID), f.Code, f.Label, f.PriceCents, f.DefaultUnits, f.Active}
}

func (s *Store) checkFee(f estimates.FeeEntry) error {
	if err := checkIDs(f.TenantID, f.ID); err != nil {
		return err
	}
	if f.AppointmentTypeID != "" {
		return checkIDs(f.AppointmentTypeID)
	}
	return nil
}

// InsertFee implements feesvc.Store.
func (s *Store) InsertFee(ctx context.Context, f estimates.FeeEntry, e audit.Event) error {
	if err := s.checkFee(f); err != nil {
		return err
	}
	err := s.write(ctx, f.TenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, insertFeeSQL, f.ID, f.TenantID, nilIfEmpty(f.AppointmentTypeID), f.Code, f.Label,
			f.PriceCents, f.DefaultUnits, f.Active, s.synthetic)
		return err
	})
	switch {
	case err == nil:
		return nil
	case isDuplicate(err):
		return feesvc.ErrDuplicateActive
	default:
		return fmt.Errorf("feepg: insert fee: %w", err)
	}
}

// UpdateFee implements feesvc.Store.
func (s *Store) UpdateFee(ctx context.Context, f estimates.FeeEntry, e audit.Event) error {
	if err := s.checkFee(f); err != nil {
		return err
	}
	err := s.write(ctx, f.TenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, updateFeeSQL, feeArgs(f)...)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return feesvc.ErrNotFound
		}
		return nil
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, feesvc.ErrNotFound):
		return err
	case isDuplicate(err):
		return feesvc.ErrDuplicateActive
	default:
		return fmt.Errorf("feepg: update fee: %w", err)
	}
}

// GetIdentity implements feesvc.Store.
func (s *Store) GetIdentity(ctx context.Context, tenantID string) (estimates.BillingIdentity, bool, error) {
	if err := checkIDs(tenantID); err != nil {
		return estimates.BillingIdentity{}, false, err
	}
	var b estimates.BillingIdentity
	ok, err := s.one(ctx, tenantID, func(r pgx.Row) error {
		return r.Scan(&b.TenantID, &b.LegalName, &b.NPI, &b.TIN, &b.AddressLine1, &b.AddressLine2, &b.City,
			&b.State, &b.Postal, &b.Phone, &b.DefaultPOS)
	}, identitySQL, tenantID)
	if err != nil {
		return estimates.BillingIdentity{}, false, fmt.Errorf("feepg: get billing identity: %w", err)
	}
	return b, ok, nil
}

// PutIdentity implements feesvc.Store.
func (s *Store) PutIdentity(ctx context.Context, b estimates.BillingIdentity, e audit.Event) error {
	if err := checkIDs(b.TenantID); err != nil {
		return err
	}
	err := s.write(ctx, b.TenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, putIdentitySQL, b.TenantID, b.LegalName, b.NPI, b.TIN, b.AddressLine1,
			nilIfEmpty(b.AddressLine2), b.City, b.State, b.Postal, nilIfEmpty(b.Phone), b.DefaultPOS, s.synthetic)
		return err
	})
	if err != nil {
		return fmt.Errorf("feepg: put billing identity: %w", err)
	}
	return nil
}

// GetClinician implements feesvc.Store.
func (s *Store) GetClinician(ctx context.Context, tenantID, userID string) (estimates.ClinicianBilling, bool, error) {
	if err := checkIDs(tenantID, userID); err != nil {
		return estimates.ClinicianBilling{}, false, err
	}
	var c estimates.ClinicianBilling
	ok, err := s.one(ctx, tenantID, func(r pgx.Row) error {
		return r.Scan(&c.TenantID, &c.UserID, &c.NPI, &c.LicenceType, &c.LicenceState, &c.Taxonomy)
	}, clinicianSQL, tenantID, userID)
	if err != nil {
		return estimates.ClinicianBilling{}, false, fmt.Errorf("feepg: get clinician billing: %w", err)
	}
	return c, ok, nil
}

// PutClinician implements feesvc.Store.
func (s *Store) PutClinician(ctx context.Context, c estimates.ClinicianBilling, e audit.Event) error {
	if err := checkIDs(c.TenantID, c.UserID); err != nil {
		return err
	}
	err := s.write(ctx, c.TenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, putClinicianSQL, c.TenantID, c.UserID, c.NPI, nilIfEmpty(c.LicenceType),
			nilIfEmpty(c.LicenceState), nilIfEmpty(c.Taxonomy), s.synthetic)
		return err
	})
	if err != nil {
		return fmt.Errorf("feepg: put clinician billing: %w", err)
	}
	return nil
}

// GetSelfPay implements feesvc.Store.
func (s *Store) GetSelfPay(ctx context.Context, tenantID, clientRef string) (bool, bool, error) {
	if err := checkIDs(tenantID, clientRef); err != nil {
		return false, false, err
	}
	var v bool
	ok, err := s.one(ctx, tenantID, func(r pgx.Row) error { return r.Scan(&v) }, selfPaySQL, tenantID, clientRef)
	if err != nil {
		return false, false, fmt.Errorf("feepg: get self-pay flag: %w", err)
	}
	return v, ok, nil
}

// PutSelfPay implements feesvc.Store.
func (s *Store) PutSelfPay(ctx context.Context, tenantID, clientRef string, selfPay bool, e audit.Event) error {
	if err := checkIDs(tenantID, clientRef); err != nil {
		return err
	}
	err := s.write(ctx, tenantID, e, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, putSelfPaySQL, tenantID, clientRef, selfPay, s.synthetic)
		return err
	})
	if err != nil {
		return fmt.Errorf("feepg: put self-pay flag: %w", err)
	}
	return nil
}
