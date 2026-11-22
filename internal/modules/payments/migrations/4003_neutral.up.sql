-- Plan v2, 22 November 2026: payments becomes a neutral base module. A charge or
-- payment is owed by a customer, billed under an account (a lease, say, owned
-- by the calling module), or both, and may be for a booking. Charge kinds are
-- open codes, so an industry layer can use its own (rent); a write-off is a
-- credit. Periodic charges carry their month and due date.

-- charges
ALTER TABLE charges RENAME COLUMN client_ref TO customer_ref;
ALTER TABLE charges RENAME COLUMN appointment_ref TO booking_ref;
ALTER TABLE charges ALTER COLUMN customer_ref DROP NOT NULL;
-- held by value only: the account belongs to the calling module
ALTER TABLE charges ADD COLUMN account_ref uuid;
ALTER TABLE charges ADD COLUMN period text CHECK (period ~ '^2[01][0-9]{2}-(0[1-9]|1[0-2])$');
ALTER TABLE charges ADD COLUMN due_on date;
ALTER TABLE charges ADD CONSTRAINT charges_owed_by CHECK (customer_ref IS NOT NULL OR account_ref IS NOT NULL);

-- Rows written before this keep their kind (session_fee), which the open
-- kind check still accepts; new booking fees are booking_fee. (No UPDATE
-- here: the tables force row level security, so a migration cannot rewrite
-- rows across tenants.)
ALTER TABLE charges DROP CONSTRAINT charges_kind_check;
ALTER TABLE charges ADD CONSTRAINT charges_kind_check CHECK (kind ~ '^[a-z][a-z0-9_]{1,39}$');
ALTER TABLE charges DROP CONSTRAINT charges_check;
ALTER TABLE charges ADD CONSTRAINT charges_amount_sign CHECK (
    amount_cents <> 0
    AND (kind IN ('adjustment', 'write_off') OR amount_cents > 0)
    AND (kind <> 'write_off' OR amount_cents < 0));

ALTER INDEX charges_one_fee_per_appointment RENAME TO charges_one_fee_per_booking;
ALTER INDEX charges_tenant_client_created_at_idx RENAME TO charges_tenant_customer_created_at_idx;

-- One charge of a kind per account per period, unless voided; for a
-- customer with no account, one per customer per period.
CREATE UNIQUE INDEX charges_one_per_account_period
    ON charges (tenant_id, account_ref, kind, period)
    WHERE account_ref IS NOT NULL AND period IS NOT NULL AND voided_at IS NULL;
CREATE UNIQUE INDEX charges_one_per_customer_period
    ON charges (tenant_id, customer_ref, kind, period)
    WHERE account_ref IS NULL AND period IS NOT NULL AND voided_at IS NULL;
CREATE INDEX charges_tenant_account_created_at_idx
    ON charges (tenant_id, account_ref, created_at)
    WHERE account_ref IS NOT NULL;

-- payments
ALTER TABLE payments RENAME COLUMN client_ref TO customer_ref;
ALTER TABLE payments RENAME COLUMN appointment_ref TO booking_ref;
ALTER TABLE payments ALTER COLUMN customer_ref DROP NOT NULL;
ALTER TABLE payments ADD COLUMN account_ref uuid;
ALTER TABLE payments ADD CONSTRAINT payments_paid_by CHECK (customer_ref IS NOT NULL OR account_ref IS NOT NULL);

ALTER INDEX payments_tenant_appointment_idx RENAME TO payments_tenant_booking_idx;
ALTER INDEX payments_tenant_client_created_at_idx RENAME TO payments_tenant_customer_created_at_idx;
CREATE INDEX payments_tenant_account_created_at_idx
    ON payments (tenant_id, account_ref, created_at)
    WHERE account_ref IS NOT NULL;
