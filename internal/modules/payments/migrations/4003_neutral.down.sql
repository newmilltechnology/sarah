-- Back to the shape of 4001 and 4002. It fails, by design, if any row uses
-- what only 4003 allows: no customer, an open kind (booking_fee included), or
-- a write-off.

DROP INDEX payments_tenant_account_created_at_idx;
ALTER INDEX payments_tenant_customer_created_at_idx RENAME TO payments_tenant_client_created_at_idx;
ALTER INDEX payments_tenant_booking_idx RENAME TO payments_tenant_appointment_idx;
ALTER TABLE payments DROP CONSTRAINT payments_paid_by;
ALTER TABLE payments DROP COLUMN account_ref;
ALTER TABLE payments ALTER COLUMN customer_ref SET NOT NULL;
ALTER TABLE payments RENAME COLUMN booking_ref TO appointment_ref;
ALTER TABLE payments RENAME COLUMN customer_ref TO client_ref;

DROP INDEX charges_tenant_account_created_at_idx;
DROP INDEX charges_one_per_customer_period;
DROP INDEX charges_one_per_account_period;
ALTER INDEX charges_tenant_customer_created_at_idx RENAME TO charges_tenant_client_created_at_idx;
ALTER INDEX charges_one_fee_per_booking RENAME TO charges_one_fee_per_appointment;

ALTER TABLE charges DROP CONSTRAINT charges_amount_sign;
ALTER TABLE charges ADD CONSTRAINT charges_check CHECK (amount_cents <> 0 AND (kind = 'adjustment' OR amount_cents > 0));
ALTER TABLE charges DROP CONSTRAINT charges_kind_check;
ALTER TABLE charges ADD CONSTRAINT charges_kind_check CHECK (kind IN ('session_fee', 'late_cancel_fee', 'no_show_fee', 'adjustment'));

ALTER TABLE charges DROP CONSTRAINT charges_owed_by;
ALTER TABLE charges DROP COLUMN due_on;
ALTER TABLE charges DROP COLUMN period;
ALTER TABLE charges DROP COLUMN account_ref;
ALTER TABLE charges ALTER COLUMN customer_ref SET NOT NULL;
ALTER TABLE charges RENAME COLUMN booking_ref TO appointment_ref;
ALTER TABLE charges RENAME COLUMN customer_ref TO client_ref;
