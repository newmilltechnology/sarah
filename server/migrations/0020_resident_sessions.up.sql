-- 0020 resident sessions: only the SHA-256 of the session token is kept.
-- An ended session keeps its row with ended_at set.
CREATE TABLE resident_sessions (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    resident_id text NOT NULL,
    token_sha256 text NOT NULL UNIQUE,
    created_at timestamptz NOT NULL,
    last_seen_at timestamptz NOT NULL,
    ended_at timestamptz,
    synthetic boolean NOT NULL
);

ALTER TABLE resident_sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE resident_sessions FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON resident_sessions FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON resident_sessions TO newmill_app;
