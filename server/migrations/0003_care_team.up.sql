CREATE TABLE care_team (
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    clinician_id uuid NOT NULL REFERENCES users (id),
    client_ref text NOT NULL
);

ALTER TABLE care_team ENABLE ROW LEVEL SECURITY;
ALTER TABLE care_team FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON care_team FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);
