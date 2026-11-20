-- How the clinic and each clinician appear on estimates and superbills.
-- The TIN is the clinic tax number (9 digits); the module classes it P1
-- so it never reaches a log.
CREATE TABLE billing_identity (
    tenant_id uuid PRIMARY KEY REFERENCES tenants (id),
    legal_name text NOT NULL CHECK (char_length(legal_name) BETWEEN 1 AND 200),
    npi text NOT NULL CHECK (npi ~ '^[0-9]{10}$'),
    tin text NOT NULL CHECK (tin ~ '^[0-9]{9}$'),
    address_line1 text NOT NULL,
    address_line2 text,
    city text NOT NULL,
    state text NOT NULL CHECK (state ~ '^[A-Z]{2}$'),
    postal text NOT NULL CHECK (postal ~ '^[0-9]{5}(-[0-9]{4})?$'),
    phone text,
    default_pos text NOT NULL DEFAULT '11' CHECK (default_pos ~ '^[0-9]{2}$'),
    synthetic boolean NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE billing_identity ENABLE ROW LEVEL SECURITY;
ALTER TABLE billing_identity FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON billing_identity FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

CREATE TABLE clinician_billing (
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    user_id uuid NOT NULL REFERENCES users (id),
    npi text NOT NULL CHECK (npi ~ '^[0-9]{10}$'),
    licence_type text,
    licence_state text CHECK (licence_state IS NULL OR licence_state ~ '^[A-Z]{2}$'),
    taxonomy text CHECK (taxonomy IS NULL OR taxonomy ~ '^[0-9A-Z]{9}X$'),
    synthetic boolean NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, user_id)
);

ALTER TABLE clinician_billing ENABLE ROW LEVEL SECURITY;
ALTER TABLE clinician_billing FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON clinician_billing FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON billing_identity TO newmill_app;
GRANT SELECT, INSERT, UPDATE ON clinician_billing TO newmill_app;
