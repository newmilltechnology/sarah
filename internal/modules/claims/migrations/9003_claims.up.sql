-- 9003 claims and their service lines. Money is integer cents. Diagnosis and
-- procedure codes are clinical PHI (P2). A claim is never deleted; the lines
-- of a draft are replaced when the draft is edited.
CREATE TABLE claims (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    -- client_ref identifies a Client Record client by value only.
    client_ref uuid NOT NULL,
    -- control_number is CLM01, the first 20 hex digits of id; the payer
    -- echoes it on the 835 and the 277CA.
    control_number text NOT NULL CHECK (control_number ~ '^[0-9a-f]{20}$'),
    rendering_npi text NOT NULL CHECK (rendering_npi ~ '^[0-9]{10}$'),
    rendering_taxonomy text NOT NULL,
    -- rendering_user_ref names a staff user by value only.
    rendering_user_ref uuid,
    billing_npi text NOT NULL CHECK (billing_npi ~ '^[0-9]{10}$'),
    billing_taxonomy text NOT NULL,
    payer_ref uuid NOT NULL REFERENCES claim_payers (id),
    payer_id text NOT NULL,
    member_id text NOT NULL,
    relationship text NOT NULL CHECK (relationship IN ('self', 'spouse', 'child', 'other')),
    diagnoses text[] NOT NULL CHECK (cardinality(diagnoses) BETWEEN 1 AND 12),
    frequency text NOT NULL CHECK (frequency IN ('original', 'replacement', 'void')),
    original_ref text,
    CHECK ((frequency = 'original') = (original_ref IS NULL)),
    status text NOT NULL CHECK (status IN ('draft', 'ready', 'submitted', 'accepted', 'rejected', 'paid', 'partially_paid', 'denied')),
    total_cents bigint NOT NULL CHECK (total_cents > 0),
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, control_number)
);

CREATE INDEX claims_tenant_client_idx ON claims (tenant_id, client_ref, created_at);

CREATE TABLE claim_lines (
    claim_id uuid NOT NULL REFERENCES claims (id),
    line_number integer NOT NULL CHECK (line_number BETWEEN 1 AND 50),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    service_date date NOT NULL,
    code text NOT NULL,
    modifiers text[] NOT NULL CHECK (cardinality(modifiers) <= 4),
    units integer NOT NULL CHECK (units BETWEEN 1 AND 999),
    charge_cents bigint NOT NULL CHECK (charge_cents > 0),
    place_of_service text NOT NULL CHECK (place_of_service ~ '^[0-9]{2}$'),
    diag_pointers integer[] NOT NULL CHECK (cardinality(diag_pointers) BETWEEN 1 AND 4),
    synthetic boolean NOT NULL,
    PRIMARY KEY (claim_id, line_number)
);

ALTER TABLE claims ENABLE ROW LEVEL SECURITY;
ALTER TABLE claims FORCE ROW LEVEL SECURITY;
ALTER TABLE claim_lines ENABLE ROW LEVEL SECURITY;
ALTER TABLE claim_lines FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON claims FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

CREATE POLICY tenant_isolation ON claim_lines FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON claims TO newmill_app;
GRANT SELECT, INSERT, DELETE ON claim_lines TO newmill_app;
