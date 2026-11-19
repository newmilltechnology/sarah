-- 0009 care_team keys (queue task 665; architecture audit v1, R2). A membership
-- gets an id, a uuid client reference, a start and an ended date that keeps
-- history; at most one active row per clinic, clinician and client.
--
-- care_team forces row level security on its owner, and the policy reads
-- app.tenant_id, which a migration does not set. The duplicate sweep spans
-- every clinic, so the force is lifted for that one statement only, inside
-- this migration's transaction, and put back at once.
ALTER TABLE care_team NO FORCE ROW LEVEL SECURITY;
DELETE FROM care_team a
    USING care_team b
    WHERE a.ctid > b.ctid
      AND a.tenant_id = b.tenant_id
      AND a.clinician_id = b.clinician_id
      AND a.client_ref = b.client_ref;
ALTER TABLE care_team FORCE ROW LEVEL SECURITY;

ALTER TABLE care_team ALTER COLUMN client_ref TYPE uuid USING client_ref::uuid;
ALTER TABLE care_team ADD COLUMN id uuid PRIMARY KEY DEFAULT gen_random_uuid();
ALTER TABLE care_team ADD COLUMN started_at timestamptz NOT NULL DEFAULT now();
ALTER TABLE care_team ADD COLUMN ended_at timestamptz;
ALTER TABLE care_team ADD CONSTRAINT care_team_ended_after_start
    CHECK (ended_at IS NULL OR ended_at >= started_at);

CREATE UNIQUE INDEX care_team_one_active ON care_team (tenant_id, clinician_id, client_ref)
    WHERE ended_at IS NULL;
CREATE INDEX care_team_by_clinician ON care_team (tenant_id, clinician_id)
    WHERE ended_at IS NULL;
