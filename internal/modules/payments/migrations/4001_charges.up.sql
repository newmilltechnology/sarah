CREATE TABLE charges (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    -- client_ref and appointment_ref are held by value only: this module must
    -- not depend on Client Record or Scheduling at the database level.
    client_ref uuid NOT NULL,
    appointment_ref uuid,
    kind text NOT NULL CHECK (kind IN ('session_fee', 'late_cancel_fee', 'no_show_fee', 'adjustment')),
    amount_cents bigint NOT NULL,
    currency text NOT NULL CHECK (currency = 'USD'),
    CHECK (amount_cents <> 0 AND (kind = 'adjustment' OR amount_cents > 0)),
    voided_at timestamptz,
    voided_by uuid REFERENCES users (id),
    created_by uuid REFERENCES users (id),
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX charges_one_fee_per_appointment
    ON charges (tenant_id, appointment_ref, kind)
    WHERE appointment_ref IS NOT NULL AND voided_at IS NULL;

CREATE INDEX charges_tenant_client_created_at_idx
    ON charges (tenant_id, client_ref, created_at);

ALTER TABLE charges ENABLE ROW LEVEL SECURITY;
ALTER TABLE charges FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON charges FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON charges TO newmill_app;
