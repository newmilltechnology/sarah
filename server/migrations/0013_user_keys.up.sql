-- 0013 user keys (queue task 674; Work Order 000190, D5). FIDO2 security
-- keys a user may use as the second factor beside TOTP. A removed key keeps
-- its row with removed_at set; the app role has no DELETE.
CREATE TABLE user_keys (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    user_id uuid NOT NULL REFERENCES users (id),
    credential_id bytea NOT NULL,
    public_key bytea NOT NULL,
    sign_count bigint NOT NULL DEFAULT 0,
    aaguid bytea,
    backup_eligible boolean NOT NULL DEFAULT false,
    backup_state boolean NOT NULL DEFAULT false,
    name text NOT NULL,
    created_at timestamptz NOT NULL,
    last_used_at timestamptz,
    removed_at timestamptz,
    synthetic boolean NOT NULL,
    CONSTRAINT user_keys_tenant_credential_key UNIQUE (tenant_id, credential_id)
);

CREATE INDEX user_keys_user ON user_keys (tenant_id, user_id) WHERE removed_at IS NULL;

ALTER TABLE user_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE user_keys FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON user_keys FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON user_keys TO newmill_app;
