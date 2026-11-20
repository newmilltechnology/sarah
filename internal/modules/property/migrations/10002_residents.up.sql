-- Residents: the people who rent (P1). Synthetic only in this version.
CREATE TABLE property_residents (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    first_name text NOT NULL CHECK (char_length(first_name) BETWEEN 1 AND 80),
    last_name text NOT NULL CHECK (char_length(last_name) BETWEEN 1 AND 80),
    email text NOT NULL DEFAULT '' CHECK (char_length(email) <= 254),
    phone text NOT NULL DEFAULT '' CHECK (phone = '' OR phone ~ '^\+[1-9][0-9]{7,14}$'),
    email_ok boolean NOT NULL DEFAULT false,
    sms_ok boolean NOT NULL DEFAULT false,
    CHECK (NOT email_ok OR email <> ''),
    CHECK (NOT sms_ok OR phone <> ''),
    archived_at timestamptz,
    created_by uuid REFERENCES users (id),
    synthetic boolean NOT NULL CHECK (synthetic),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id)
);

CREATE INDEX property_residents_tenant_name_idx ON property_residents (tenant_id, last_name, first_name);

ALTER TABLE property_residents ENABLE ROW LEVEL SECURITY;
ALTER TABLE property_residents FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON property_residents FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON property_residents TO newmill_app;
