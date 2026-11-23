-- Messages. The body is sealed with the field key, bound to its tenant,
-- conversation and message id. Messages are never edited or deleted: the
-- app role gets INSERT and SELECT only.
CREATE TABLE messaging_messages (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    conversation_id uuid NOT NULL REFERENCES messaging_conversations (id),
    seq integer NOT NULL CHECK (seq >= 1),
    author_kind text NOT NULL CHECK (author_kind IN ('staff', 'customer')),
    author_id text NOT NULL CHECK (author_id ~ '^[A-Za-z0-9_-]{1,128}$'),
    body_enc bytea NOT NULL CHECK (octet_length(body_enc) >= 29),
    created_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    UNIQUE (conversation_id, seq)
);

ALTER TABLE messaging_messages ENABLE ROW LEVEL SECURITY;
ALTER TABLE messaging_messages FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON messaging_messages FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON messaging_messages TO newmill_app;
