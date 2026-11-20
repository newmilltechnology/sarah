-- 0014 user invites (staff sign-up; Nicky, 2026-11-20). An admin adds a
-- staff member and gets a one-time setup code to hand over; the staff member
-- uses it once, within its time, to set up their authenticator app and their
-- own password. Only a hash of the code is kept. A used or replaced code
-- keeps its row with used_at set; the app role has no DELETE.
CREATE TABLE user_invites (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    user_id uuid NOT NULL REFERENCES users (id),
    code_hash bytea NOT NULL,
    created_by uuid REFERENCES users (id),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    used_at timestamptz
);

CREATE INDEX user_invites_open ON user_invites (tenant_id, user_id) WHERE used_at IS NULL;

ALTER TABLE user_invites ENABLE ROW LEVEL SECURITY;
ALTER TABLE user_invites FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON user_invites FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON user_invites TO newmill_app;
