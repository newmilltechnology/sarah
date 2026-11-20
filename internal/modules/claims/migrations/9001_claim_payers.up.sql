-- 9001 claim payers: the insurance payers a clinic bills. Configuration, not PHI.
CREATE TABLE claim_payers (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 60),
    payer_id text NOT NULL CHECK (payer_id ~ '^[0-9A-Za-z][0-9A-Za-z-]{0,79}$'),
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, payer_id)
);

ALTER TABLE claim_payers ENABLE ROW LEVEL SECURITY;
ALTER TABLE claim_payers FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON claim_payers FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON claim_payers TO newmill_app;
