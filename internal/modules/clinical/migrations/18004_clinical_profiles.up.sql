-- 18004: the clinical profile of a customer. insurer_sex is the sex as
-- recorded with the insurer, for claims; it is not a gender identity.
-- customer_ref names a customer of the customers module, with no foreign key
-- across the module line.
CREATE TABLE clinical_profiles (
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    customer_ref uuid NOT NULL,
    insurer_sex text NOT NULL CHECK (insurer_sex IN ('M', 'F', 'U')),
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, customer_ref)
);

ALTER TABLE clinical_profiles ENABLE ROW LEVEL SECURITY;
ALTER TABLE clinical_profiles FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON clinical_profiles FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON clinical_profiles TO newmill_app;
