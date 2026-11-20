-- 6001 notify send log: one row per reminder key per clinic, so each
-- reminder goes out once even across restarts. The key is the hash the planner makes
-- of appointment id, start, channel and offset; no address, name or message
-- text is stored here. outcome is NULL while a send is in flight.
CREATE TABLE notify_send_log (
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    key text NOT NULL CHECK (key ~ '^[A-Za-z0-9_.:-]{1,64}$'),
    outcome text CHECK (outcome IN ('sent', 'no_address', 'refused', 'failed')),
    provider_message_id text CHECK (char_length(provider_message_id) <= 200),
    attempts integer NOT NULL DEFAULT 1,
    claimed_at timestamptz NOT NULL,
    finished_at timestamptz,
    PRIMARY KEY (tenant_id, key)
);

ALTER TABLE notify_send_log ENABLE ROW LEVEL SECURITY;
ALTER TABLE notify_send_log FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON notify_send_log FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON notify_send_log TO newmill_app;
