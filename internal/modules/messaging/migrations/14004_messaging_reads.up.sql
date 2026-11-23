-- Read marks: how far each reader has read each conversation. A mark only
-- moves forward (the store writes GREATEST).
CREATE TABLE messaging_reads (
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    conversation_id uuid NOT NULL REFERENCES messaging_conversations (id),
    reader_kind text NOT NULL CHECK (reader_kind IN ('staff', 'customer')),
    reader_id text NOT NULL CHECK (reader_id ~ '^[A-Za-z0-9_-]{1,128}$'),
    last_read_seq integer NOT NULL CHECK (last_read_seq >= 0),
    read_at timestamptz NOT NULL,
    PRIMARY KEY (conversation_id, reader_kind, reader_id)
);

CREATE INDEX messaging_reads_reader ON messaging_reads (tenant_id, reader_kind, reader_id);

ALTER TABLE messaging_reads ENABLE ROW LEVEL SECURITY;
ALTER TABLE messaging_reads FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON messaging_reads FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON messaging_reads TO newmill_app;
GRANT UPDATE (last_read_seq, read_at) ON messaging_reads TO newmill_app;
