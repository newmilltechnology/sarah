-- The rent ledger (P1): charges, payments and refunds per lease. Amounts,
-- opaque processor references and idempotency keys only; no card data.
CREATE TABLE property_charges (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    lease_id uuid NOT NULL,
    kind text NOT NULL CHECK (kind IN ('rent', 'late_fee', 'deposit', 'fee', 'adjustment')),
    period text CHECK (period ~ '^2[01][0-9]{2}-(0[1-9]|1[0-2])$'),
    CHECK ((kind IN ('rent', 'late_fee')) = (period IS NOT NULL)),
    amount_cents bigint NOT NULL CHECK (amount_cents BETWEEN -10000000 AND 10000000),
    CHECK (amount_cents <> 0 AND (kind = 'adjustment' OR amount_cents > 0)),
    currency text NOT NULL CHECK (currency = 'USD'),
    due_on date NOT NULL,
    voided_at timestamptz,
    voided_by uuid REFERENCES users (id),
    created_by uuid REFERENCES users (id),
    synthetic boolean NOT NULL CHECK (synthetic),
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, lease_id) REFERENCES property_leases (tenant_id, id)
);

-- One rent and one late fee per lease per month, unless voided.
CREATE UNIQUE INDEX property_charges_one_per_period
    ON property_charges (tenant_id, lease_id, kind, period)
    WHERE period IS NOT NULL AND voided_at IS NULL;

CREATE INDEX property_charges_lease_idx ON property_charges (tenant_id, lease_id, due_on);

ALTER TABLE property_charges ENABLE ROW LEVEL SECURITY;
ALTER TABLE property_charges FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON property_charges FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON property_charges TO newmill_app;

CREATE TABLE property_payments (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    lease_id uuid NOT NULL,
    resident_id uuid,
    amount_cents bigint NOT NULL CHECK (amount_cents BETWEEN 1 AND 10000000),
    currency text NOT NULL CHECK (currency = 'USD'),
    method text NOT NULL CHECK (method IN ('card', 'cash', 'check')),
    status text NOT NULL CHECK (status IN ('pending', 'succeeded', 'failed', 'refunded', 'partly_refunded')),
    processor text,
    processor_ref text,
    idempotency_key text NOT NULL,
    refunded_cents bigint NOT NULL DEFAULT 0 CHECK (refunded_cents >= 0 AND refunded_cents <= amount_cents),
    decline_code text,
    created_by uuid REFERENCES users (id),
    synthetic boolean NOT NULL CHECK (synthetic),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, idempotency_key),
    CHECK (method = 'card' OR processor_ref IS NULL),
    FOREIGN KEY (tenant_id, lease_id) REFERENCES property_leases (tenant_id, id),
    FOREIGN KEY (tenant_id, resident_id) REFERENCES property_residents (tenant_id, id)
);

CREATE INDEX property_payments_lease_idx ON property_payments (tenant_id, lease_id, created_at);

ALTER TABLE property_payments ENABLE ROW LEVEL SECURITY;
ALTER TABLE property_payments FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON property_payments FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON property_payments TO newmill_app;

CREATE TABLE property_payment_refunds (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    payment_id uuid NOT NULL,
    amount_cents bigint NOT NULL CHECK (amount_cents > 0),
    refund_ref text,
    idempotency_key text NOT NULL,
    created_by uuid REFERENCES users (id),
    synthetic boolean NOT NULL CHECK (synthetic),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, idempotency_key),
    FOREIGN KEY (tenant_id, payment_id) REFERENCES property_payments (tenant_id, id)
);

ALTER TABLE property_payment_refunds ENABLE ROW LEVEL SECURITY;
ALTER TABLE property_payment_refunds FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON property_payment_refunds FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

-- Refunds are append-only: no UPDATE and no DELETE.
GRANT SELECT, INSERT ON property_payment_refunds TO newmill_app;
