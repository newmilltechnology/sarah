-- 9006 claim inbox: the durable clearinghouse inbox. Files a clearinghouse
-- returned (999, 277CA, 835) are kept here until the service takes them, so
-- each file is applied once even when the clearinghouse is polled again; the
-- cursor is where the next poll starts. A file is never deleted by the app:
-- taking it sets delivered_at.
CREATE TABLE claim_inbox (
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    provider text NOT NULL CHECK (provider ~ '^[a-z]{1,20}$'),
    external_id text NOT NULL CHECK (external_id ~ '^[0-9A-Za-z-]{1,128}$'),
    kind text NOT NULL CHECK (kind IN ('999', '277CA', '835')),
    data bytea NOT NULL CHECK (length(data) > 0),
    received_at timestamptz NOT NULL,
    added_at timestamptz NOT NULL,
    delivered_at timestamptz,
    synthetic boolean NOT NULL,
    PRIMARY KEY (tenant_id, provider, external_id)
);

CREATE INDEX claim_inbox_pending_idx ON claim_inbox (tenant_id, provider, received_at) WHERE delivered_at IS NULL;

ALTER TABLE claim_inbox ENABLE ROW LEVEL SECURITY;
ALTER TABLE claim_inbox FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON claim_inbox FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON claim_inbox TO newmill_app;

CREATE TABLE claim_inbox_cursors (
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    provider text NOT NULL CHECK (provider ~ '^[a-z]{1,20}$'),
    cursor_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, provider)
);

ALTER TABLE claim_inbox_cursors ENABLE ROW LEVEL SECURITY;
ALTER TABLE claim_inbox_cursors FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON claim_inbox_cursors FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON claim_inbox_cursors TO newmill_app;
