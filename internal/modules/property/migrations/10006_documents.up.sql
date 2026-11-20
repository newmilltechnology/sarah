-- Documents (P1). The bytes are sealed with the core field key
-- (internal/fieldcrypt, AES-256-GCM) before they reach this table; the
-- database never holds them in plain. No UPDATE and no DELETE: a document is
-- replaced by adding a new one.
CREATE TABLE property_documents (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    owner_type text NOT NULL CHECK (owner_type IN ('property', 'unit', 'lease', 'resident')),
    owner_id uuid NOT NULL,
    title text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 200),
    kind text NOT NULL CHECK (kind IN ('lease', 'notice', 'inspection', 'other')),
    content_type text NOT NULL CHECK (content_type IN ('application/pdf', 'image/png', 'image/jpeg', 'text/plain')),
    size_bytes bigint NOT NULL CHECK (size_bytes BETWEEN 1 AND 5242880),
    sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    content_enc bytea NOT NULL,
    created_by uuid REFERENCES users (id),
    synthetic boolean NOT NULL CHECK (synthetic),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX property_documents_owner_idx ON property_documents (tenant_id, owner_type, owner_id);

ALTER TABLE property_documents ENABLE ROW LEVEL SECURITY;
ALTER TABLE property_documents FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON property_documents FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON property_documents TO newmill_app;
