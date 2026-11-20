-- 8001 portal forms: the intake form definitions. A saved version is
-- final: the app role may insert and read, never update or delete; a change
-- is a new version. The fields are clinic configuration, held as JSON.
CREATE TABLE portal_forms (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    name text NOT NULL,
    version integer NOT NULL CHECK (version > 0),
    fields jsonb NOT NULL,
    created_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    UNIQUE (tenant_id, name, version)
);

ALTER TABLE portal_forms ENABLE ROW LEVEL SECURITY;
ALTER TABLE portal_forms FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON portal_forms FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON portal_forms TO newmill_app;
