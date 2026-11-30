-- The tables come back empty, as 8001 and 8003 made them.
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

CREATE TABLE portal_submissions (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    link_id uuid NOT NULL UNIQUE REFERENCES portal_links (id),
    client_id uuid NOT NULL,
    form_id uuid NOT NULL REFERENCES portal_forms (id),
    form_version integer NOT NULL CHECK (form_version > 0),
    answers_enc bytea NOT NULL,
    submitted_at timestamptz NOT NULL,
    synthetic boolean NOT NULL
);

CREATE INDEX portal_submissions_by_client ON portal_submissions (tenant_id, client_id, submitted_at);

ALTER TABLE portal_submissions ENABLE ROW LEVEL SECURITY;
ALTER TABLE portal_submissions FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON portal_submissions FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON portal_submissions TO newmill_app;
