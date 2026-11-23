-- The forms module: templates, frozen versions, responses and signatures.
-- Answers and signature marks are sealed by the server with the field key
-- before they reach these tables; no column holds them in the clear.

CREATE TABLE forms_templates (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 200),
    status text NOT NULL CHECK (status IN ('active', 'retired')),
    draft jsonb,
    draft_by uuid,
    draft_at timestamptz,
    CHECK ((draft IS NULL) = (draft_by IS NULL) AND (draft IS NULL) = (draft_at IS NULL)),
    created_by uuid NOT NULL,
    created_at timestamptz NOT NULL,
    synthetic boolean NOT NULL
);

CREATE INDEX forms_templates_tenant_idx ON forms_templates (tenant_id, name);

CREATE TABLE forms_versions (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    template_id uuid NOT NULL REFERENCES forms_templates (id),
    version integer NOT NULL CHECK (version BETWEEN 1 AND 1000000),
    definition jsonb NOT NULL,
    definition_sha256 text NOT NULL CHECK (definition_sha256 ~ '^[0-9a-f]{64}$'),
    published_by uuid NOT NULL,
    published_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    UNIQUE (template_id, version)
);

CREATE TABLE forms_responses (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    template_id uuid NOT NULL REFERENCES forms_templates (id),
    version_id uuid NOT NULL REFERENCES forms_versions (id),
    owner_type text NOT NULL CHECK (owner_type ~ '^[a-z][a-z0-9_]{0,30}(\.[a-z][a-z0-9_]{0,30})?$'),
    owner_id text NOT NULL CHECK (owner_id ~ '^[A-Za-z0-9_-]{1,128}$'),
    class smallint NOT NULL CHECK (class BETWEEN 1 AND 3),
    status text NOT NULL CHECK (status IN ('draft', 'submitted', 'signed', 'voided')),
    answers_sealed bytea,
    amends uuid REFERENCES forms_responses (id),
    created_by uuid NOT NULL,
    created_at timestamptz NOT NULL,
    submitted_at timestamptz,
    signed_at timestamptz,
    voided_by uuid,
    voided_at timestamptz,
    void_reason text CHECK (void_reason IN ('entered_in_error', 'wrong_owner', 'withdrawn')),
    synthetic boolean NOT NULL,
    CHECK (status = 'draft' OR status = 'voided' OR (submitted_at IS NOT NULL AND answers_sealed IS NOT NULL)),
    CHECK ((status = 'signed') <= (signed_at IS NOT NULL)),
    CHECK ((status = 'voided') = (voided_at IS NOT NULL)
        AND (voided_at IS NULL) = (voided_by IS NULL)
        AND (voided_at IS NULL) = (void_reason IS NULL))
);

CREATE INDEX forms_responses_owner_idx ON forms_responses (tenant_id, owner_type, owner_id, created_at);
CREATE INDEX forms_responses_amends_idx ON forms_responses (tenant_id, amends) WHERE amends IS NOT NULL;

CREATE TABLE forms_signatures (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    response_id uuid NOT NULL UNIQUE REFERENCES forms_responses (id),
    kind text NOT NULL CHECK (kind IN ('typed', 'drawn')),
    signer_kind text NOT NULL CHECK (signer_kind IN ('staff', 'in_person')),
    signer_user_id uuid NOT NULL,
    identity_check text NOT NULL CHECK (identity_check IN ('staff_session')),
    consent_given boolean NOT NULL CHECK (consent_given),
    consent_text text NOT NULL CHECK (char_length(consent_text) BETWEEN 1 AND 500),
    mark_sealed bytea NOT NULL,
    document_sha256 text NOT NULL CHECK (document_sha256 ~ '^[0-9a-f]{64}$'),
    pdf_document_id text CHECK (pdf_document_id ~ '^[A-Za-z0-9_-]{1,128}$'),
    pdf_sha256 text CHECK (pdf_sha256 ~ '^[0-9a-f]{64}$'),
    CHECK ((pdf_document_id IS NULL) = (pdf_sha256 IS NULL)),
    signed_at timestamptz NOT NULL,
    synthetic boolean NOT NULL
);

ALTER TABLE forms_templates ENABLE ROW LEVEL SECURITY;
ALTER TABLE forms_templates FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON forms_templates FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

ALTER TABLE forms_versions ENABLE ROW LEVEL SECURITY;
ALTER TABLE forms_versions FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON forms_versions FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

ALTER TABLE forms_responses ENABLE ROW LEVEL SECURITY;
ALTER TABLE forms_responses FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON forms_responses FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

ALTER TABLE forms_signatures ENABLE ROW LEVEL SECURITY;
ALTER TABLE forms_signatures FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON forms_signatures FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

-- A response moves only forward: draft to submitted or voided, submitted to
-- signed or voided, signed to voided. Once out of draft, nothing but the
-- status and its own stamps changes.
CREATE OR REPLACE FUNCTION forms_response_guard() RETURNS trigger
    LANGUAGE plpgsql SECURITY INVOKER SET search_path = public AS $$
BEGIN
    IF OLD.status = 'draft' AND NEW.status = 'draft'
        AND (to_jsonb(NEW) - 'answers_sealed') = (to_jsonb(OLD) - 'answers_sealed') THEN
        RETURN NEW;
    END IF;
    IF NOT ((OLD.status = 'draft' AND NEW.status IN ('submitted', 'voided'))
        OR (OLD.status = 'submitted' AND NEW.status IN ('signed', 'voided'))
        OR (OLD.status = 'signed' AND NEW.status = 'voided')) THEN
        RAISE EXCEPTION 'response status change not allowed';
    END IF;
    IF OLD.status = 'draft' AND NEW.status = 'submitted' THEN
        IF (to_jsonb(NEW) - 'answers_sealed' - 'status' - 'submitted_at')
            <> (to_jsonb(OLD) - 'answers_sealed' - 'status' - 'submitted_at') THEN
            RAISE EXCEPTION 'response is final';
        END IF;
        RETURN NEW;
    END IF;
    IF (to_jsonb(NEW) - 'status' - 'signed_at' - 'voided_by' - 'voided_at' - 'void_reason')
        <> (to_jsonb(OLD) - 'status' - 'signed_at' - 'voided_by' - 'voided_at' - 'void_reason') THEN
        RAISE EXCEPTION 'response is final';
    END IF;
    IF OLD.signed_at IS NOT NULL AND NEW.signed_at IS DISTINCT FROM OLD.signed_at THEN
        RAISE EXCEPTION 'response is final';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER forms_response_guard BEFORE UPDATE ON forms_responses
    FOR EACH ROW EXECUTE FUNCTION forms_response_guard();

-- A signature is written once; its stored PDF is filled in once, from empty.
CREATE OR REPLACE FUNCTION forms_signature_guard() RETURNS trigger
    LANGUAGE plpgsql SECURITY INVOKER SET search_path = public AS $$
BEGIN
    IF OLD.pdf_document_id IS NULL
        AND (to_jsonb(NEW) - 'pdf_document_id' - 'pdf_sha256') = (to_jsonb(OLD) - 'pdf_document_id' - 'pdf_sha256') THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'signature is final';
END;
$$;

CREATE TRIGGER forms_signature_guard BEFORE UPDATE ON forms_signatures
    FOR EACH ROW EXECUTE FUNCTION forms_signature_guard();

GRANT SELECT, INSERT ON forms_templates TO newmill_app;
GRANT UPDATE (status, draft, draft_by, draft_at) ON forms_templates TO newmill_app;
GRANT SELECT, INSERT ON forms_versions TO newmill_app;
GRANT SELECT, INSERT ON forms_responses TO newmill_app;
GRANT UPDATE (answers_sealed, status, submitted_at, signed_at, voided_by, voided_at, void_reason) ON forms_responses TO newmill_app;
GRANT SELECT, INSERT ON forms_signatures TO newmill_app;
GRANT UPDATE (pdf_document_id, pdf_sha256) ON forms_signatures TO newmill_app;
