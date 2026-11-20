-- 0012 audit outbox (queue task 673; Work Order 000190, D13). A care-team
-- change and its pending audit record are saved in one transaction; a relay
-- later moves each pending record into the hash chain. An addition grants
-- nothing until its record is in the chain (activated_at stays NULL until
-- then); a removal takes effect at once and only its record waits.
CREATE TABLE audit_outbox (
    id bigserial PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    actor_user_id uuid,
    action text NOT NULL,
    object_type text NOT NULL,
    object_id text,
    outcome text NOT NULL,
    source text,
    "at" timestamptz NOT NULL,
    activates_member uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    delivered_at timestamptz
);

CREATE INDEX audit_outbox_pending ON audit_outbox (tenant_id, id) WHERE delivered_at IS NULL;

ALTER TABLE audit_outbox ENABLE ROW LEVEL SECURITY;
ALTER TABLE audit_outbox FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON audit_outbox FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON audit_outbox TO newmill_app;
GRANT USAGE ON SEQUENCE audit_outbox_id_seq TO newmill_app;

ALTER TABLE care_team ADD COLUMN activated_at timestamptz;

-- Rows from before the outbox were audited first, so they are active. The
-- update spans every clinic, and the policy reads app.tenant_id, which a
-- migration does not set; the force is lifted for this one statement only,
-- as 0009 does, and put back at once.
ALTER TABLE care_team NO FORCE ROW LEVEL SECURITY;
UPDATE care_team SET activated_at = started_at;
ALTER TABLE care_team FORCE ROW LEVEL SECURITY;
