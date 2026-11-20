-- 9002 claim coverages: each client's insurance coverage with a payer.
CREATE TABLE claim_coverages (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    -- client_ref identifies a Client Record client by value only.
    client_ref uuid NOT NULL,
    payer_ref uuid NOT NULL REFERENCES claim_payers (id),
    member_id text NOT NULL CHECK (member_id ~ '^[0-9A-Za-z][0-9A-Za-z-]{0,79}$'),
    relationship text NOT NULL CHECK (relationship IN ('self', 'spouse', 'child', 'other')),
    priority text NOT NULL CHECK (priority IN ('primary', 'secondary')),
    effective_from date NOT NULL,
    effective_to date,
    CHECK (effective_to IS NULL OR effective_to >= effective_from),
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX claim_coverages_tenant_client_idx ON claim_coverages (tenant_id, client_ref);

ALTER TABLE claim_coverages ENABLE ROW LEVEL SECURITY;
ALTER TABLE claim_coverages FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON claim_coverages FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON claim_coverages TO newmill_app;
