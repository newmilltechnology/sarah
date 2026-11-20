CREATE TABLE telehealth_join_tokens (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    visit_id uuid NOT NULL REFERENCES telehealth_visits (id),
    role text NOT NULL CHECK (role IN ('clinician', 'client')),
    -- SHA-256 of the join link secret. The secret itself is never stored.
    token_hash bytea NOT NULL CHECK (length(token_hash) = 32),
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT telehealth_join_tokens_hash_key UNIQUE (token_hash)
);

CREATE INDEX telehealth_join_tokens_visit
    ON telehealth_join_tokens (tenant_id, visit_id);

ALTER TABLE telehealth_join_tokens ENABLE ROW LEVEL SECURITY;
ALTER TABLE telehealth_join_tokens FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON telehealth_join_tokens FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON telehealth_join_tokens TO newmill_app;
