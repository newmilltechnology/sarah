-- Approved vendors: outside companies the administrator approved for
-- repairs (P0, business contact details only).
CREATE TABLE property_vendors (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 120),
    trade text NOT NULL CHECK (trade IN ('plumbing', 'electrical', 'heating_cooling', 'appliance', 'structural', 'pest', 'other')),
    phone text NOT NULL DEFAULT '' CHECK (phone = '' OR phone ~ '^\+[1-9][0-9]{7,14}$'),
    email text NOT NULL DEFAULT '' CHECK (char_length(email) <= 254),
    archived_at timestamptz,
    created_by uuid REFERENCES users (id),
    synthetic boolean NOT NULL CHECK (synthetic),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id)
);

CREATE INDEX property_vendors_tenant_name_idx ON property_vendors (tenant_id, name);

ALTER TABLE property_vendors ENABLE ROW LEVEL SECURITY;
ALTER TABLE property_vendors FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON property_vendors FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON property_vendors TO newmill_app;
