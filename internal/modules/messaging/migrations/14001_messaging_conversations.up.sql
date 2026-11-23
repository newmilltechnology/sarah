-- Conversations between a business's staff and one customer. The subject is
-- sealed with the field key (internal/fieldcrypt); no column holds it in
-- clear. customer_id names a customer of the customers base (until plan v2
-- step 3, the client record) by id only: no foreign key between modules.
CREATE TABLE messaging_conversations (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    customer_id text NOT NULL CHECK (customer_id ~ '^[A-Za-z0-9_-]{1,128}$'),
    subject_enc bytea NOT NULL CHECK (octet_length(subject_enc) >= 29),
    status text NOT NULL CHECK (status IN ('open', 'closed')),
    created_by_kind text NOT NULL CHECK (created_by_kind IN ('staff', 'customer')),
    created_by text NOT NULL CHECK (created_by ~ '^[A-Za-z0-9_-]{1,128}$'),
    created_at timestamptz NOT NULL,
    last_message_at timestamptz NOT NULL,
    last_seq integer NOT NULL CHECK (last_seq >= 1),
    last_staff_seq integer NOT NULL DEFAULT 0 CHECK (last_staff_seq >= 0 AND last_staff_seq <= last_seq),
    last_staff_at timestamptz,
    last_customer_seq integer NOT NULL DEFAULT 0 CHECK (last_customer_seq >= 0 AND last_customer_seq <= last_seq),
    last_alert_seq integer NOT NULL DEFAULT 0 CHECK (last_alert_seq >= 0 AND last_alert_seq <= last_staff_seq),
    closed_by text,
    closed_at timestamptz,
    CHECK ((status = 'closed') = (closed_at IS NOT NULL)),
    CHECK ((closed_by IS NULL) = (closed_at IS NULL)),
    synthetic boolean NOT NULL
);

CREATE INDEX messaging_conversations_list ON messaging_conversations (tenant_id, status, last_message_at DESC);
CREATE INDEX messaging_conversations_customer ON messaging_conversations (tenant_id, customer_id);
CREATE INDEX messaging_conversations_alert ON messaging_conversations (tenant_id, last_staff_at)
    WHERE last_staff_seq > last_alert_seq;

ALTER TABLE messaging_conversations ENABLE ROW LEVEL SECURITY;
ALTER TABLE messaging_conversations FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON messaging_conversations FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON messaging_conversations TO newmill_app;
GRANT UPDATE (status, last_message_at, last_seq, last_staff_seq, last_staff_at, last_customer_seq,
    last_alert_seq, closed_by, closed_at) ON messaging_conversations TO newmill_app;
