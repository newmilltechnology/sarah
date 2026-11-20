-- Good Faith Estimates (45 CFR 149.610). client_name and client_dob are the
-- snapshot printed on the issued estimate, which is part of the medical
-- record. An issued estimate is final: the trigger below lets it change only
-- to superseded, and refuses lines on anything but a draft.
CREATE TABLE gfe (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    client_ref uuid NOT NULL,
    client_name text NOT NULL CHECK (char_length(client_name) BETWEEN 1 AND 200),
    client_dob date NOT NULL,
    primary_service text NOT NULL CHECK (char_length(primary_service) BETWEEN 1 AND 500),
    scheduled_on date,
    recur_every text CHECK (recur_every IN ('week', 'two_weeks', 'month')),
    recur_count integer CHECK (recur_count BETWEEN 1 AND 60),
    recur_from date,
    recur_to date,
    CHECK ((recur_every IS NULL) = (recur_count IS NULL)
        AND (recur_every IS NULL) = (recur_from IS NULL)
        AND (recur_every IS NULL) = (recur_to IS NULL)),
    CHECK (recur_to IS NULL OR (recur_to >= recur_from AND recur_to <= recur_from + interval '12 months')),
    diagnoses text[] NOT NULL DEFAULT '{}' CHECK (cardinality(diagnoses) <= 12),
    status text NOT NULL CHECK (status IN ('draft', 'issued', 'superseded')),
    due_by date,
    issued_at timestamptz,
    delivery text CHECK (delivery IN ('paper', 'electronic')),
    supersedes_id uuid REFERENCES gfe (id),
    doc_sha256 text CHECK (doc_sha256 IS NULL OR doc_sha256 ~ '^[0-9a-f]{64}$'),
    CHECK (status = 'draft' OR (issued_at IS NOT NULL AND doc_sha256 IS NOT NULL)),
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX gfe_tenant_client_status_idx ON gfe (tenant_id, client_ref, status);

ALTER TABLE gfe ENABLE ROW LEVEL SECURITY;
ALTER TABLE gfe FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON gfe FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

CREATE TABLE gfe_line (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    gfe_id uuid NOT NULL REFERENCES gfe (id),
    position integer NOT NULL CHECK (position >= 1),
    rendering_clinician_id uuid REFERENCES users (id),
    date_of_service date,
    code text NOT NULL CHECK (code ~ '^([0-9]{5}|[0-9]{4}[FTU]|[A-V][0-9]{4})$'),
    modifiers text[] NOT NULL DEFAULT '{}' CHECK (cardinality(modifiers) <= 4),
    label text NOT NULL CHECK (char_length(label) BETWEEN 1 AND 200),
    units integer NOT NULL CHECK (units BETWEEN 1 AND 99),
    charge_cents bigint NOT NULL CHECK (charge_cents BETWEEN 0 AND 10000000),
    place_of_service text NOT NULL CHECK (place_of_service ~ '^[0-9]{2}$'),
    diag_pointers integer[] NOT NULL DEFAULT '{}' CHECK (cardinality(diag_pointers) <= 4),
    rendering_npi text CHECK (rendering_npi IS NULL OR rendering_npi ~ '^[0-9]{10}$'),
    synthetic boolean NOT NULL,
    UNIQUE (gfe_id, position)
);

ALTER TABLE gfe_line ENABLE ROW LEVEL SECURITY;
ALTER TABLE gfe_line FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON gfe_line FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

CREATE OR REPLACE FUNCTION estimates_gfe_issued_guard() RETURNS trigger
    LANGUAGE plpgsql SECURITY INVOKER SET search_path = public AS $$
BEGIN
    IF OLD.status = 'draft' THEN
        RETURN NEW;
    END IF;
    IF OLD.status = 'issued' AND NEW.status = 'superseded'
        AND (to_jsonb(NEW) - 'status' - 'updated_at') = (to_jsonb(OLD) - 'status' - 'updated_at') THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'issued estimate is final';
END;
$$;

CREATE TRIGGER gfe_issued_guard BEFORE UPDATE ON gfe
    FOR EACH ROW EXECUTE FUNCTION estimates_gfe_issued_guard();

CREATE OR REPLACE FUNCTION estimates_gfe_line_guard() RETURNS trigger
    LANGUAGE plpgsql SECURITY INVOKER SET search_path = public AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM gfe WHERE id = NEW.gfe_id AND status = 'draft') THEN
        RAISE EXCEPTION 'lines change only on a draft estimate';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER gfe_line_guard BEFORE INSERT OR UPDATE ON gfe_line
    FOR EACH ROW EXECUTE FUNCTION estimates_gfe_line_guard();

GRANT SELECT, INSERT, UPDATE ON gfe TO newmill_app;
GRANT SELECT, INSERT, UPDATE ON gfe_line TO newmill_app;
