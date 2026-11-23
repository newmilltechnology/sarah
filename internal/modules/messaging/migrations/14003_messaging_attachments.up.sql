-- Attachments: a file on a message, sent through the core's upload path
-- (module "messaging", kind "attachment", ref = this row's id). The bytes
-- are in the upload store, sealed by the core; the file name is sealed here.
-- upload_id names the core's upload by id: no foreign key, so this module's
-- tables stand alone.
CREATE TABLE messaging_attachments (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    message_id uuid NOT NULL REFERENCES messaging_messages (id),
    conversation_id uuid NOT NULL REFERENCES messaging_conversations (id),
    name_enc bytea NOT NULL CHECK (octet_length(name_enc) >= 29),
    content_type text NOT NULL CHECK (content_type IN ('application/pdf', 'image/jpeg', 'image/png')),
    size_bytes bigint NOT NULL CHECK (size_bytes > 0),
    sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    upload_id uuid,
    status text NOT NULL CHECK (status IN ('pending', 'ready')),
    CHECK ((status = 'pending') = (upload_id IS NULL)),
    created_by text NOT NULL CHECK (created_by ~ '^[A-Za-z0-9_-]{1,128}$'),
    created_at timestamptz NOT NULL,
    synthetic boolean NOT NULL
);

CREATE INDEX messaging_attachments_message ON messaging_attachments (tenant_id, message_id);

ALTER TABLE messaging_attachments ENABLE ROW LEVEL SECURITY;
ALTER TABLE messaging_attachments FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON messaging_attachments FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON messaging_attachments TO newmill_app;
GRANT UPDATE (upload_id, status) ON messaging_attachments TO newmill_app;
