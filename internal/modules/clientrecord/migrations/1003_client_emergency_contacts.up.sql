CREATE TABLE client_emergency_contacts (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id uuid NOT NULL REFERENCES clients (id),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    name text,
    relationship text,
    phone text,
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE client_emergency_contacts ENABLE ROW LEVEL SECURITY;
ALTER TABLE client_emergency_contacts FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON client_emergency_contacts FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON client_emergency_contacts TO newmill_app;
