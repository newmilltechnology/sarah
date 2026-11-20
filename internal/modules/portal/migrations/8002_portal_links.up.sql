-- 8002 portal links: single-use links for one client, one purpose and one
-- form version. Only the SHA-256 of the token is kept. A link is never
-- deleted: used, locked, revoked and expired links keep their rows.
-- client_id names a Client Record client by value only, with no foreign key
-- into that module.
CREATE TABLE portal_links (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    client_id uuid NOT NULL,
    form_id uuid NOT NULL REFERENCES portal_forms (id),
    purpose text NOT NULL CHECK (purpose IN ('intake')),
    token_hash bytea NOT NULL CHECK (octet_length(token_hash) = 32),
    created_by uuid NOT NULL REFERENCES users (id),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    failed_checks integer NOT NULL DEFAULT 0 CHECK (failed_checks >= 0),
    locked_at timestamptz,
    revoked_at timestamptz,
    synthetic boolean NOT NULL,
    CHECK (expires_at > created_at)
);

CREATE UNIQUE INDEX portal_links_token_hash ON portal_links (tenant_id, token_hash);
CREATE INDEX portal_links_by_client ON portal_links (tenant_id, client_id, created_at);

ALTER TABLE portal_links ENABLE ROW LEVEL SECURITY;
ALTER TABLE portal_links FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON portal_links FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON portal_links TO newmill_app;
