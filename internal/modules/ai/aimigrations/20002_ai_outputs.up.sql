-- A suggestion's output, sealed with the field key and bound to its tenant
-- and suggestion ("ai.output:" + tenant + ":" + suggestion). The purge job
-- blanks output_enc (an empty value) once it expires or the person decides;
-- the app role may insert, read, and update output_enc only.
CREATE TABLE ai_outputs (
    tenant_id uuid NOT NULL,
    request_id uuid PRIMARY KEY REFERENCES ai_requests (id),
    output_enc bytea NOT NULL CHECK (octet_length(output_enc) = 0 OR octet_length(output_enc) >= 29),
    expires_at timestamptz NOT NULL
);

CREATE INDEX ai_outputs_expiry ON ai_outputs (tenant_id, expires_at) WHERE octet_length(output_enc) > 0;

ALTER TABLE ai_outputs ENABLE ROW LEVEL SECURITY;
ALTER TABLE ai_outputs FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON ai_outputs FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON ai_outputs TO newmill_app;
GRANT UPDATE (output_enc) ON ai_outputs TO newmill_app;
