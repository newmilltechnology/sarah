-- Superbills: itemized statements a self-pay client sends to their
-- insurer. Written once when issued: no UPDATE is granted. client_ref and
-- appointment_ref name other module records by value only.
CREATE TABLE superbill (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    client_ref uuid NOT NULL,
    client_name text NOT NULL CHECK (char_length(client_name) BETWEEN 1 AND 200),
    client_dob date NOT NULL,
    client_address text NOT NULL CHECK (char_length(client_address) BETWEEN 1 AND 500),
    period_from date NOT NULL,
    period_to date NOT NULL,
    CHECK (period_to >= period_from),
    diagnoses text[] NOT NULL DEFAULT '{}' CHECK (cardinality(diagnoses) <= 12),
    issued_at timestamptz NOT NULL,
    doc_sha256 text NOT NULL CHECK (doc_sha256 ~ '^[0-9a-f]{64}$'),
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX superbill_tenant_client_period_idx ON superbill (tenant_id, client_ref, period_from);

ALTER TABLE superbill ENABLE ROW LEVEL SECURITY;
ALTER TABLE superbill FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON superbill FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

CREATE TABLE superbill_line (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    superbill_id uuid NOT NULL REFERENCES superbill (id),
    position integer NOT NULL CHECK (position >= 1),
    appointment_ref uuid,
    date_of_service date NOT NULL,
    code text NOT NULL CHECK (code ~ '^([0-9]{5}|[0-9]{4}[FTU]|[A-V][0-9]{4})$'),
    modifiers text[] NOT NULL DEFAULT '{}' CHECK (cardinality(modifiers) <= 4),
    label text NOT NULL CHECK (char_length(label) BETWEEN 1 AND 200),
    units integer NOT NULL CHECK (units BETWEEN 1 AND 99),
    charge_cents bigint NOT NULL CHECK (charge_cents BETWEEN 0 AND 10000000),
    place_of_service text NOT NULL CHECK (place_of_service ~ '^[0-9]{2}$'),
    diag_pointers integer[] NOT NULL DEFAULT '{}' CHECK (cardinality(diag_pointers) <= 4),
    rendering_npi text CHECK (rendering_npi IS NULL OR rendering_npi ~ '^[0-9]{10}$'),
    paid_cents bigint NOT NULL CHECK (paid_cents >= 0 AND paid_cents <= units * charge_cents),
    synthetic boolean NOT NULL,
    UNIQUE (superbill_id, position)
);

ALTER TABLE superbill_line ENABLE ROW LEVEL SECURITY;
ALTER TABLE superbill_line FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON superbill_line FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON superbill TO newmill_app;
GRANT SELECT, INSERT ON superbill_line TO newmill_app;
