-- 0019 resident sign-in codes (internal/residentweb; Nicky, 2026-11-20: the
-- property build's resident portal). A code is kept only as an HMAC under a
-- server key; a used, expired or replaced code stays, marked. No address is
-- stored here: the property module owns residents and their addresses.
CREATE TABLE resident_codes (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    resident_id text NOT NULL,
    code_hmac text NOT NULL,
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    used_at timestamptz,
    synthetic boolean NOT NULL
);

CREATE INDEX resident_codes_live ON resident_codes (tenant_id, resident_id, created_at) WHERE used_at IS NULL;

ALTER TABLE resident_codes ENABLE ROW LEVEL SECURITY;
ALTER TABLE resident_codes FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON resident_codes FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON resident_codes TO newmill_app;
