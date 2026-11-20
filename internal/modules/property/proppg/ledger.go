package proppg

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
)

const chargeCols = `id::text, tenant_id::text, lease_id::text, kind, COALESCE(period, ''), amount_cents, currency, due_on,
	voided_at, synthetic, created_at`

func scanCharge(row scanner) (property.Charge, error) {
	var c property.Charge
	var kind string
	var voided *time.Time
	if err := row.Scan(&c.ID, &c.TenantID, &c.LeaseID, &kind, &c.Period, &c.Amount.Cents, &c.Amount.Currency, &c.DueOn,
		&voided, &c.Synthetic, &c.CreatedAt); err != nil {
		return property.Charge{}, err
	}
	c.Kind, c.DueOn, c.CreatedAt = property.ChargeKind(kind), c.DueOn.UTC(), c.CreatedAt.UTC()
	c.VoidedAt, c.Voided = utcPtr(voided), voided != nil
	return c, nil
}

// InsertCharge implements propsvc.Store. A second live rent or late fee for
// the same lease and month is a duplicate.
func (s *Store) InsertCharge(ctx context.Context, c property.Charge, by string) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if !optionalUUIDsOK(by) {
		return ErrInvalid
	}
	return s.tx(ctx, c.TenantID, "insert charge", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO property_charges
			(id, tenant_id, lease_id, kind, period, amount_cents, currency, due_on, created_by, synthetic, created_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9::uuid, $10, $11)`,
			c.ID, c.TenantID, c.LeaseID, string(c.Kind), nullable(c.Period), c.Amount.Cents, c.Amount.Currency, c.DueOn,
			nullable(by), c.Synthetic, c.CreatedAt.UTC())
		return classify(err)
	})
}

// GetCharge implements propsvc.Store.
func (s *Store) GetCharge(ctx context.Context, tenantID, id string) (property.Charge, error) {
	if !uuidsOK(id) {
		return property.Charge{}, ErrInvalid
	}
	var c property.Charge
	err := s.tx(ctx, tenantID, "get charge", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		c, err = scanCharge(tx.QueryRow(ctx, `SELECT `+chargeCols+` FROM property_charges WHERE id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID))
		return one(err)
	})
	return c, err
}

// VoidCharge implements propsvc.Store. A charge is voided once.
func (s *Store) VoidCharge(ctx context.Context, tenantID, id, by string, at time.Time) error {
	if !uuidsOK(id) || !optionalUUIDsOK(by) {
		return ErrInvalid
	}
	return s.tx(ctx, tenantID, "void charge", func(ctx context.Context, tx pgx.Tx) error {
		var voided *time.Time
		if err := tx.QueryRow(ctx, `SELECT voided_at FROM property_charges WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`,
			id, tenantID).Scan(&voided); err != nil {
			return one(err)
		}
		if voided != nil {
			return propsvc.ErrAlreadyVoided
		}
		_, err := tx.Exec(ctx, `UPDATE property_charges SET voided_at = $3, voided_by = $4::uuid WHERE id = $1::uuid AND tenant_id = $2::uuid`,
			id, tenantID, at.UTC(), nullable(by))
		return err
	})
}

const paymentCols = `id::text, tenant_id::text, lease_id::text, COALESCE(resident_id::text, ''), amount_cents, currency, method, status,
	COALESCE(processor_ref, ''), idempotency_key, refunded_cents, synthetic, created_at, updated_at`

func scanPayment(row scanner) (property.Payment, error) {
	var p property.Payment
	var method, status string
	if err := row.Scan(&p.ID, &p.TenantID, &p.LeaseID, &p.ResidentID, &p.Amount.Cents, &p.Amount.Currency, &method, &status,
		&p.ProcessorRef, &p.IdempotencyKey, &p.Refunded.Cents, &p.Synthetic, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return property.Payment{}, err
	}
	p.Refunded.Currency = p.Amount.Currency
	p.Method, p.Status = payments.Method(method), payments.PaymentStatus(status)
	p.CreatedAt, p.UpdatedAt = p.CreatedAt.UTC(), p.UpdatedAt.UTC()
	return p, nil
}

// InsertPayment implements propsvc.Store. A reused idempotency key is a
// duplicate.
func (s *Store) InsertPayment(ctx context.Context, p property.Payment, processorName, by string) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if !optionalUUIDsOK(by, p.ResidentID) {
		return ErrInvalid
	}
	return s.tx(ctx, p.TenantID, "insert payment", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO property_payments
			(id, tenant_id, lease_id, resident_id, amount_cents, currency, method, status, processor, processor_ref,
			 idempotency_key, refunded_cents, created_by, synthetic, created_at, updated_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, $9, $10, $11, $12, $13::uuid, $14, $15, $16)`,
			p.ID, p.TenantID, p.LeaseID, nullable(p.ResidentID), p.Amount.Cents, p.Amount.Currency, string(p.Method),
			string(p.Status), nullable(processorName), nullable(p.ProcessorRef), p.IdempotencyKey, p.Refunded.Cents,
			nullable(by), p.Synthetic, p.CreatedAt.UTC(), p.UpdatedAt.UTC())
		return classify(err)
	})
}

// FinishPayment implements propsvc.Store: a pending payment becomes
// succeeded or failed, once.
func (s *Store) FinishPayment(ctx context.Context, tenantID, id string, status payments.PaymentStatus, processorRef, declineCode string, at time.Time) (property.Payment, error) {
	if !uuidsOK(id) {
		return property.Payment{}, ErrInvalid
	}
	if status != payments.Succeeded && status != payments.Failed {
		return property.Payment{}, propsvc.ErrNotPending
	}
	var p property.Payment
	err := s.tx(ctx, tenantID, "finish payment", func(ctx context.Context, tx pgx.Tx) error {
		var current string
		if err := tx.QueryRow(ctx, `SELECT status FROM property_payments WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`,
			id, tenantID).Scan(&current); err != nil {
			return one(err)
		}
		if payments.PaymentStatus(current) != payments.Pending {
			return propsvc.ErrNotPending
		}
		var err error
		p, err = scanPayment(tx.QueryRow(ctx, `UPDATE property_payments SET status = $3, processor_ref = $4, decline_code = $5, updated_at = $6
			WHERE id = $1::uuid AND tenant_id = $2::uuid RETURNING `+paymentCols,
			id, tenantID, string(status), nullable(processorRef), nullable(declineCode), at.UTC()))
		return err
	})
	return p, err
}

// GetPayment implements propsvc.Store.
func (s *Store) GetPayment(ctx context.Context, tenantID, id string) (property.Payment, error) {
	if !uuidsOK(id) {
		return property.Payment{}, ErrInvalid
	}
	var p property.Payment
	err := s.tx(ctx, tenantID, "get payment", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		p, err = scanPayment(tx.QueryRow(ctx, `SELECT `+paymentCols+` FROM property_payments WHERE id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID))
		return one(err)
	})
	return p, err
}

// AddRefund implements propsvc.Store: the refund row is appended and the
// payment's refunded total and status move, in one transaction.
func (s *Store) AddRefund(ctx context.Context, r propsvc.Refund) (property.Payment, error) {
	if !uuidsOK(r.ID, r.PaymentID) || !optionalUUIDsOK(r.By) || r.IdempotencyKey == "" {
		return property.Payment{}, ErrInvalid
	}
	var p property.Payment
	err := s.tx(ctx, r.TenantID, "add refund", func(ctx context.Context, tx pgx.Tx) error {
		var status string
		var amount, refunded int64
		var synthetic bool
		if err := tx.QueryRow(ctx, `SELECT status, amount_cents, refunded_cents, synthetic FROM property_payments
			WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, r.PaymentID, r.TenantID).Scan(&status, &amount, &refunded, &synthetic); err != nil {
			return one(err)
		}
		if st := payments.PaymentStatus(status); st != payments.Succeeded && st != payments.PartlyRefunded {
			return propsvc.ErrNotRefundable
		}
		if r.Amount.Cents <= 0 || refunded+r.Amount.Cents > amount {
			return propsvc.ErrRefundTooLarge
		}
		if _, err := tx.Exec(ctx, `INSERT INTO property_payment_refunds
			(id, tenant_id, payment_id, amount_cents, refund_ref, idempotency_key, created_by, synthetic, created_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7::uuid, $8, $9)`,
			r.ID, r.TenantID, r.PaymentID, r.Amount.Cents, nullable(r.RefundRef), r.IdempotencyKey, nullable(r.By), synthetic, r.At.UTC()); err != nil {
			return classify(err)
		}
		next := payments.PartlyRefunded
		if refunded+r.Amount.Cents == amount {
			next = payments.Refunded
		}
		var err error
		p, err = scanPayment(tx.QueryRow(ctx, `UPDATE property_payments SET refunded_cents = refunded_cents + $3, status = $4, updated_at = $5
			WHERE id = $1::uuid AND tenant_id = $2::uuid RETURNING `+paymentCols,
			r.PaymentID, r.TenantID, r.Amount.Cents, string(next), r.At.UTC()))
		return err
	})
	return p, err
}

// Ledger implements propsvc.Store: a lease's charges and payments, oldest
// first.
func (s *Store) Ledger(ctx context.Context, tenantID, leaseID string) ([]property.Charge, []property.Payment, error) {
	if !uuidsOK(leaseID) {
		return nil, nil, ErrInvalid
	}
	var cs []property.Charge
	var ps []property.Payment
	err := s.tx(ctx, tenantID, "ledger", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+chargeCols+` FROM property_charges WHERE tenant_id = $1::uuid AND lease_id = $2::uuid
			ORDER BY created_at, id`, tenantID, leaseID)
		if err != nil {
			return err
		}
		if cs, err = collect(rows, scanCharge); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT `+paymentCols+` FROM property_payments WHERE tenant_id = $1::uuid AND lease_id = $2::uuid
			ORDER BY created_at, id`, tenantID, leaseID)
		if err != nil {
			return err
		}
		ps, err = collect(rows, scanPayment)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	return cs, ps, nil
}
