-- 9005 claim remittances: the payer's answer for a claim, from an 835. A
-- remittance is final once written: insert and read only. Adjustments and
-- line payments are kept as JSON arrays of the module's own shapes.
CREATE TABLE claim_remittances (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    claim_id uuid NOT NULL REFERENCES claims (id),
    payer_claim_control_number text NOT NULL,
    status_code text NOT NULL,
    charge_cents bigint NOT NULL,
    paid_cents bigint NOT NULL,
    patient_resp_cents bigint NOT NULL,
    adjustments jsonb NOT NULL CHECK (jsonb_typeof(adjustments) = 'array'),
    lines jsonb NOT NULL CHECK (jsonb_typeof(lines) = 'array'),
    received_at timestamptz NOT NULL,
    synthetic boolean NOT NULL
);

CREATE INDEX claim_remittances_tenant_claim_idx ON claim_remittances (tenant_id, claim_id, received_at);

ALTER TABLE claim_remittances ENABLE ROW LEVEL SECURITY;
ALTER TABLE claim_remittances FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON claim_remittances FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON claim_remittances TO newmill_app;
