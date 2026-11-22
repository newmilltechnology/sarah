// Package paypg implements paysvc.Store on PostgreSQL over the payments
// module's charges, payments and payment_refunds tables (migrations 4001 to
// 4003).
//
// Every operation runs inside tenancy.WithTenant, so row level security scopes
// the transaction to the tenant, and every value is bound as a parameter. Ids
// that are not canonical uuids are refused before the database. Database
// errors come back as a fixed message with at most the SQLSTATE code, never
// the server's detail text. Nothing here deletes a row.
package paypg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/paysvc"
	"newmill-platform/internal/tenancy"
)

// ErrMissingPool is returned by New when it is given a nil pool.
var ErrMissingPool = errors.New("paypg: missing pool")

// ErrInvalid is returned for a value that fails validation before the
// database, such as an id that is not a canonical uuid.
var ErrInvalid = errors.New("paypg: invalid value")

// Store is a paysvc.Store backed by PostgreSQL.
type Store struct {
	pool tenancy.Pool
}

var _ paysvc.Store = (*Store)(nil)

// New returns a Store over pool.
func New(pool tenancy.Pool) (*Store, error) {
	if pool == nil {
		return nil, ErrMissingPool
	}
	return &Store{pool: pool}, nil
}

// dbErr is a fixed operation message plus the SQLSTATE code when there was
// one. It holds no original error, so server detail can never ride along.
type dbErr struct {
	operation string
	code      string
}

func (e dbErr) Error() string {
	if e.code == "" {
		return "paypg: " + e.operation
	}
	return fmt.Sprintf("paypg: %s (SQLSTATE %s)", e.operation, e.code)
}

const uniqueViolation = "23505"

func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// final passes through the store's own sentinel errors, tenancy's invalid
// tenant error and dbErr, and turns anything else into a dbErr.
func final(operation string, err error) error {
	if err == nil {
		return nil
	}
	for _, keep := range []error{tenancy.ErrInvalidTenantID, ErrInvalid, paysvc.ErrNotFound, paysvc.ErrDuplicate,
		paysvc.ErrAlreadyVoided, paysvc.ErrNotPending, paysvc.ErrRefundTooLarge, paysvc.ErrNotRefundable} {
		if errors.Is(err, keep) {
			return err
		}
	}
	if _, ok := err.(dbErr); ok {
		return err
	}
	return dbErr{operation: operation, code: sqlState(err)}
}

// nullable returns nil for an empty string, so it is stored as NULL.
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

const chargeCols = `id::text, tenant_id::text, COALESCE(customer_ref::text, ''), COALESCE(account_ref::text, ''),
	COALESCE(booking_ref::text, ''), kind, COALESCE(period, ''), due_on, amount_cents, currency, voided_at, synthetic, created_at`

func scanCharge(row scanner) (payments.Charge, error) {
	var (
		c        payments.Charge
		kind     string
		voidedAt *time.Time
		dueOn    *time.Time
	)
	if err := row.Scan(&c.ID, &c.TenantID, &c.CustomerRef, &c.AccountRef, &c.BookingRef, &kind, &c.Period, &dueOn,
		&c.Amount.Cents, &c.Amount.Currency, &voidedAt, &c.Synthetic, &c.CreatedAt); err != nil {
		return payments.Charge{}, err
	}
	c.Kind = payments.ChargeKind(kind)
	c.CreatedAt = c.CreatedAt.UTC()
	if dueOn != nil {
		c.DueOn = time.Date(dueOn.Year(), dueOn.Month(), dueOn.Day(), 0, 0, 0, 0, time.UTC)
	}
	if voidedAt != nil {
		t := voidedAt.UTC()
		c.Voided, c.VoidedAt = true, &t
	}
	return c, nil
}

const paymentCols = `id::text, tenant_id::text, COALESCE(customer_ref::text, ''), COALESCE(account_ref::text, ''),
	COALESCE(booking_ref::text, ''),
	amount_cents, currency, method, status, COALESCE(processor_ref, ''), idempotency_key,
	refunded_cents, synthetic, created_at, updated_at`

func scanPayment(row scanner) (payments.Payment, error) {
	var (
		p              payments.Payment
		method, status string
	)
	if err := row.Scan(&p.ID, &p.TenantID, &p.CustomerRef, &p.AccountRef, &p.BookingRef, &p.Amount.Cents, &p.Amount.Currency,
		&method, &status, &p.ProcessorRef, &p.IdempotencyKey, &p.Refunded.Cents, &p.Synthetic,
		&p.CreatedAt, &p.UpdatedAt); err != nil {
		return payments.Payment{}, err
	}
	p.Refunded.Currency = p.Amount.Currency
	p.Method, p.Status = payments.Method(method), payments.PaymentStatus(status)
	p.CreatedAt, p.UpdatedAt = p.CreatedAt.UTC(), p.UpdatedAt.UTC()
	return p, nil
}

// InsertCharge implements paysvc.Store.
func (s *Store) InsertCharge(ctx context.Context, c payments.Charge, by string) error {
	if err := c.Validate(); err != nil {
		return ErrInvalid
	}
	if !optionalUUIDsOK(by) {
		return ErrInvalid
	}
	var voidedAt, dueOn any
	if c.VoidedAt != nil {
		voidedAt = c.VoidedAt.UTC()
	}
	if !c.DueOn.IsZero() {
		dueOn = c.DueOn
	}
	err := tenancy.WithTenant(ctx, s.pool, c.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO charges
			(id, tenant_id, customer_ref, account_ref, booking_ref, kind, period, due_on, amount_cents, currency,
			 voided_at, voided_by, created_by, synthetic, created_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6, $7, $8::date, $9, $10, $11, $12::uuid, $13::uuid, $14, $15)`,
			c.ID, c.TenantID, nullable(c.CustomerRef), nullable(c.AccountRef), nullable(c.BookingRef), string(c.Kind),
			nullable(c.Period), dueOn, c.Amount.Cents, c.Amount.Currency, voidedAt, nil, nullable(by), c.Synthetic, c.CreatedAt.UTC())
		if sqlState(err) == uniqueViolation {
			return paysvc.ErrDuplicate
		}
		return err
	})
	return final("insert charge", err)
}

// GetCharge implements paysvc.Store.
func (s *Store) GetCharge(ctx context.Context, tenantID, chargeID string) (payments.Charge, error) {
	if !uuidsOK(tenantID, chargeID) {
		return payments.Charge{}, ErrInvalid
	}
	var c payments.Charge
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		c, err = scanCharge(tx.QueryRow(ctx, `SELECT `+chargeCols+` FROM charges WHERE id = $1::uuid AND tenant_id = $2::uuid`, chargeID, tenantID))
		if errors.Is(err, pgx.ErrNoRows) {
			return paysvc.ErrNotFound
		}
		return err
	})
	return c, final("get charge", err)
}

// VoidCharge implements paysvc.Store.
func (s *Store) VoidCharge(ctx context.Context, tenantID, chargeID, by string, at time.Time) error {
	if !uuidsOK(tenantID, chargeID) || !optionalUUIDsOK(by) || at.IsZero() {
		return ErrInvalid
	}
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var voided bool
		err := tx.QueryRow(ctx, `SELECT voided_at IS NOT NULL FROM charges WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`,
			chargeID, tenantID).Scan(&voided)
		if errors.Is(err, pgx.ErrNoRows) {
			return paysvc.ErrNotFound
		}
		if err != nil {
			return err
		}
		if voided {
			return paysvc.ErrAlreadyVoided
		}
		_, err = tx.Exec(ctx, `UPDATE charges SET voided_at = $3, voided_by = $4::uuid WHERE id = $1::uuid AND tenant_id = $2::uuid`,
			chargeID, tenantID, at.UTC(), nullable(by))
		return err
	})
	return final("void charge", err)
}

// InsertPayment implements paysvc.Store.
func (s *Store) InsertPayment(ctx context.Context, p payments.Payment, processorName, by string) error {
	if err := p.Validate(); err != nil {
		return ErrInvalid
	}
	if !optionalUUIDsOK(by) {
		return ErrInvalid
	}
	err := tenancy.WithTenant(ctx, s.pool, p.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO payments
			(id, tenant_id, customer_ref, account_ref, booking_ref, amount_cents, currency, method, status, processor, processor_ref,
			 idempotency_key, refunded_cents, created_by, synthetic, created_at, updated_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6, $7, $8, $9, $10, $11, $12, $13, $14::uuid, $15, $16, $17)`,
			p.ID, p.TenantID, nullable(p.CustomerRef), nullable(p.AccountRef), nullable(p.BookingRef), p.Amount.Cents, p.Amount.Currency, string(p.Method),
			string(p.Status), nullable(processorName), nullable(p.ProcessorRef), p.IdempotencyKey, p.Refunded.Cents,
			nullable(by), p.Synthetic, p.CreatedAt.UTC(), p.UpdatedAt.UTC())
		if sqlState(err) == uniqueViolation {
			return paysvc.ErrDuplicate
		}
		return err
	})
	return final("insert payment", err)
}

// FinishPayment implements paysvc.Store.
func (s *Store) FinishPayment(ctx context.Context, tenantID, paymentID string, status payments.PaymentStatus, processorRef, declineCode string, at time.Time) (payments.Payment, error) {
	if !uuidsOK(tenantID, paymentID) || at.IsZero() {
		return payments.Payment{}, ErrInvalid
	}
	if payments.PaymentTransition(payments.Pending, status) != nil {
		return payments.Payment{}, paysvc.ErrNotPending
	}
	var p payments.Payment
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var current string
		err := tx.QueryRow(ctx, `SELECT status FROM payments WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`,
			paymentID, tenantID).Scan(&current)
		if errors.Is(err, pgx.ErrNoRows) {
			return paysvc.ErrNotFound
		}
		if err != nil {
			return err
		}
		if payments.PaymentStatus(current) != payments.Pending {
			return paysvc.ErrNotPending
		}
		p, err = scanPayment(tx.QueryRow(ctx, `UPDATE payments
			SET status = $3, processor_ref = $4, decline_code = $5, updated_at = $6
			WHERE id = $1::uuid AND tenant_id = $2::uuid
			RETURNING `+paymentCols,
			paymentID, tenantID, string(status), nullable(processorRef), nullable(declineCode), at.UTC()))
		return err
	})
	return p, final("finish payment", err)
}

// GetPayment implements paysvc.Store.
func (s *Store) GetPayment(ctx context.Context, tenantID, paymentID string) (payments.Payment, error) {
	if !uuidsOK(tenantID, paymentID) {
		return payments.Payment{}, ErrInvalid
	}
	var p payments.Payment
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		p, err = scanPayment(tx.QueryRow(ctx, `SELECT `+paymentCols+` FROM payments WHERE id = $1::uuid AND tenant_id = $2::uuid`, paymentID, tenantID))
		if errors.Is(err, pgx.ErrNoRows) {
			return paysvc.ErrNotFound
		}
		return err
	})
	return p, final("get payment", err)
}

// AddRefund implements paysvc.Store. The payment row is locked, so two
// refunds at once cannot together pass the amount taken.
func (s *Store) AddRefund(ctx context.Context, r paysvc.Refund) (payments.Payment, error) {
	if !uuidsOK(r.ID, r.TenantID, r.PaymentID) || !optionalUUIDsOK(r.By) || r.IdempotencyKey == "" || r.At.IsZero() {
		return payments.Payment{}, ErrInvalid
	}
	var out payments.Payment
	err := tenancy.WithTenant(ctx, s.pool, r.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		p, err := scanPayment(tx.QueryRow(ctx, `SELECT `+paymentCols+` FROM payments WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`,
			r.PaymentID, r.TenantID))
		if errors.Is(err, pgx.ErrNoRows) {
			return paysvc.ErrNotFound
		}
		if err != nil {
			return err
		}
		if p.Status != payments.Succeeded && p.Status != payments.PartlyRefunded {
			return paysvc.ErrNotRefundable
		}
		if r.Amount.Currency != p.Amount.Currency || r.Amount.Cents <= 0 || p.Refunded.Cents+r.Amount.Cents > p.Amount.Cents {
			return paysvc.ErrRefundTooLarge
		}
		_, err = tx.Exec(ctx, `INSERT INTO payment_refunds
			(id, tenant_id, payment_id, amount_cents, refund_ref, idempotency_key, created_by, synthetic, created_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7::uuid, $8, $9)`,
			r.ID, r.TenantID, r.PaymentID, r.Amount.Cents, nullable(r.RefundRef), r.IdempotencyKey, nullable(r.By), r.Synthetic, r.At.UTC())
		if sqlState(err) == uniqueViolation {
			return paysvc.ErrDuplicate
		}
		if err != nil {
			return err
		}
		total := p.Refunded.Cents + r.Amount.Cents
		status := payments.PartlyRefunded
		if total == p.Amount.Cents {
			status = payments.Refunded
		}
		out, err = scanPayment(tx.QueryRow(ctx, `UPDATE payments
			SET refunded_cents = $3, status = $4, updated_at = $5
			WHERE id = $1::uuid AND tenant_id = $2::uuid
			RETURNING `+paymentCols,
			r.PaymentID, r.TenantID, total, string(status), r.At.UTC()))
		return err
	})
	return out, final("add refund", err)
}

// ListForCustomer implements paysvc.Store: the customer's rows on no
// account.
func (s *Store) ListForCustomer(ctx context.Context, tenantID, customerID string) ([]payments.Charge, []payments.Payment, error) {
	return s.list(ctx, tenantID, customerID, "customer_ref = $2::uuid AND account_ref IS NULL", "list for customer")
}

// ListForAccount implements paysvc.Store.
func (s *Store) ListForAccount(ctx context.Context, tenantID, accountID string) ([]payments.Charge, []payments.Payment, error) {
	return s.list(ctx, tenantID, accountID, "account_ref = $2::uuid", "list for account")
}

// list reads the charges and payments matching where, a fixed condition on
// $2 written in this file; no value is formatted into it.
func (s *Store) list(ctx context.Context, tenantID, id, where, operation string) ([]payments.Charge, []payments.Payment, error) {
	if !uuidsOK(tenantID, id) {
		return nil, nil, ErrInvalid
	}
	var (
		cs []payments.Charge
		ps []payments.Payment
	)
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+chargeCols+` FROM charges
			WHERE tenant_id = $1::uuid AND `+where+` ORDER BY created_at, id`, tenantID, id)
		if err != nil {
			return err
		}
		for rows.Next() {
			c, err := scanCharge(rows)
			if err != nil {
				rows.Close()
				return err
			}
			cs = append(cs, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT `+paymentCols+` FROM payments
			WHERE tenant_id = $1::uuid AND `+where+` ORDER BY created_at, id`, tenantID, id)
		if err != nil {
			return err
		}
		for rows.Next() {
			p, err := scanPayment(rows)
			if err != nil {
				rows.Close()
				return err
			}
			ps = append(ps, p)
		}
		rows.Close()
		return rows.Err()
	})
	if err != nil {
		return nil, nil, final(operation, err)
	}
	return cs, ps, nil
}
