-- 9004 claim submissions: which clearinghouse submission and transaction set
-- carried a claim, so a 999 that rejects a set finds its claim.
CREATE TABLE claim_submissions (
    claim_id uuid NOT NULL REFERENCES claims (id),
    submission_id text NOT NULL CHECK (submission_id ~ '^[0-9A-Za-z-]{1,80}$'),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    set_control text NOT NULL CHECK (set_control ~ '^[0-9]{4,9}$'),
    provider text NOT NULL CHECK (provider IN ('fake')),
    submitted_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    PRIMARY KEY (claim_id, submission_id),
    UNIQUE (tenant_id, submission_id, set_control)
);

ALTER TABLE claim_submissions ENABLE ROW LEVEL SECURITY;
ALTER TABLE claim_submissions FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON claim_submissions FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON claim_submissions TO newmill_app;
