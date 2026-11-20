CREATE TABLE payments (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    -- held by value only, as in charges
    client_ref uuid NOT NULL,
    appointment_ref uuid,
    amount_cents bigint NOT NULL CHECK (amount_cents > 0),
    currency text NOT NULL CHECK (currency = 'USD'),
    method text NOT NULL CHECK (method IN ('card', 'cash', 'check')),
    status text NOT NULL CHECK (status IN ('pending', 'succeeded', 'failed', 'refunded', 'partly_refunded')),
    processor text,
    processor_ref text,
    idempotency_key text NOT NULL,
    refunded_cents bigint NOT NULL DEFAULT 0 CHECK (refunded_cents >= 0 AND refunded_cents <= amount_cents),
    decline_code text,
    created_by uuid REFERENCES users (id),
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, idempotency_key),
    CHECK (method = 'card' OR processor_ref IS NULL)
);

CREATE INDEX payments_tenant_client_created_at_idx
    ON payments (tenant_id, client_ref, created_at);

CREATE INDEX payments_tenant_appointment_idx
    ON payments (tenant_id, appointment_ref)
    WHERE appointment_ref IS NOT NULL;

ALTER TABLE payments ENABLE ROW LEVEL SECURITY;
ALTER TABLE payments FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON payments FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON payments TO newmill_app;

CREATE TABLE payment_refunds (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    payment_id uuid NOT NULL REFERENCES payments (id),
    amount_cents bigint NOT NULL CHECK (amount_cents > 0),
    refund_ref text,
    idempotency_key text NOT NULL,
    created_by uuid REFERENCES users (id),
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, idempotency_key)
);

ALTER TABLE payment_refunds ENABLE ROW LEVEL SECURITY;
ALTER TABLE payment_refunds FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON payment_refunds FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

-- Refunds are append-only: no UPDATE and no DELETE.
GRANT SELECT, INSERT ON payment_refunds TO newmill_app;
