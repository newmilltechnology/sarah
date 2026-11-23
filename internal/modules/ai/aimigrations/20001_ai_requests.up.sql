-- Suggestion requests: ids, codes, hashes, counts and times only, never
-- content. subject_id names a record of the owning module (subject_type) by
-- id only: no foreign key between modules.
CREATE TABLE ai_requests (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL,
    action_id text NOT NULL CHECK (action_id ~ '^[a-z][a-z0-9]{1,30}\.[a-z][a-z0-9_]{0,40}$'),
    actor_id uuid NOT NULL,
    subject_type text NOT NULL CHECK (subject_type ~ '^[a-z][a-z0-9]{1,30}$'),
    subject_id text NOT NULL CHECK (subject_id ~ '^[A-Za-z0-9_-]{1,128}$'),
    status text NOT NULL CHECK (status IN ('queued', 'running', 'ready', 'used', 'edited', 'discarded', 'expired', 'refused', 'failed')),
    code text NOT NULL DEFAULT '' CHECK (code ~ '^[a-z_]{0,32}$'),
    backend text NOT NULL DEFAULT '' CHECK (backend ~ '^[a-z0-9_]{0,32}$'),
    model_id text NOT NULL DEFAULT '' CHECK (length(model_id) <= 200),
    model_sha256 text NOT NULL DEFAULT '' CHECK (model_sha256 ~ '^([0-9a-f]{64})?$'),
    input_sha256 text NOT NULL CHECK (input_sha256 ~ '^[0-9a-f]{64}$'),
    output_sha256 text NOT NULL DEFAULT '' CHECK (output_sha256 ~ '^([0-9a-f]{64})?$'),
    tokens_in integer NOT NULL DEFAULT 0 CHECK (tokens_in >= 0),
    tokens_out integer NOT NULL DEFAULT 0 CHECK (tokens_out >= 0),
    created_at timestamptz NOT NULL,
    started_at timestamptz,
    finished_at timestamptz,
    decided_at timestamptz,
    decision text NOT NULL DEFAULT '' CHECK (decision IN ('', 'used', 'edited', 'discarded')),
    CHECK ((decision = '') = (decided_at IS NULL)),
    synthetic boolean NOT NULL
);

CREATE INDEX ai_requests_actor ON ai_requests (tenant_id, actor_id, created_at);
CREATE INDEX ai_requests_created ON ai_requests (tenant_id, created_at);
CREATE INDEX ai_requests_pending ON ai_requests (tenant_id, created_at) WHERE status IN ('queued', 'running');

ALTER TABLE ai_requests ENABLE ROW LEVEL SECURITY;
ALTER TABLE ai_requests FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON ai_requests FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON ai_requests TO newmill_app;
GRANT UPDATE (status, code, backend, model_id, model_sha256, output_sha256, tokens_in, tokens_out,
    started_at, finished_at, decided_at, decision) ON ai_requests TO newmill_app;
