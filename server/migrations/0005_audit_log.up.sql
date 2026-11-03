CREATE TABLE audit_log (
    id bigserial PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    "at" timestamptz NOT NULL DEFAULT now(),
    actor_user_id uuid,
    action text NOT NULL,
    object_type text NOT NULL,
    object_id text,
    outcome text NOT NULL,
    source text,
    prev_hash bytea,
    hash bytea NOT NULL
);

ALTER TABLE audit_log ENABLE ROW LEVEL SECURITY;
ALTER TABLE audit_log FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON audit_log FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);
