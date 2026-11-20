-- 0017 uploads: the metadata of files modules take through the core's
-- upload path (internal/uploads; Nicky, 2026-11-20). The bytes are not here:
-- they sit on disk in 1 MiB chunks, each sealed with the field key. A row is
-- never deleted; a refused or stale upload is marked abandoned.
CREATE TABLE uploads (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    module text NOT NULL,
    kind text NOT NULL,
    ref text NOT NULL,
    content_type text NOT NULL,
    size bigint NOT NULL CHECK (size > 0),
    sha256 text NOT NULL,
    status text NOT NULL CHECK (status IN ('pending', 'complete', 'abandoned')),
    next_chunk integer NOT NULL DEFAULT 0 CHECK (next_chunk >= 0),
    created_by uuid NOT NULL REFERENCES users (id),
    created_at timestamptz NOT NULL,
    closed_at timestamptz,
    synthetic boolean NOT NULL
);

CREATE INDEX uploads_pending ON uploads (tenant_id, created_at) WHERE status = 'pending';

ALTER TABLE uploads ENABLE ROW LEVEL SECURITY;
ALTER TABLE uploads FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON uploads FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON uploads TO newmill_app;
