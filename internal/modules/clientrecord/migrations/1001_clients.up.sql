CREATE TABLE clients (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    legal_name text NOT NULL,
    preferred_name text,
    pronouns text,
    date_of_birth date,
    phone text,
    email text,
    address_line1 text,
    address_line2 text,
    city text,
    region text,
    postal_code text,
    status text NOT NULL CHECK (status IN ('active', 'discharged', 'archived')) DEFAULT 'active',
    archived_at timestamptz,
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE clients ENABLE ROW LEVEL SECURITY;
ALTER TABLE clients FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON clients FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON clients TO newmill_app;
