-- 21001 construction: job sites, site logs and their revisions, safety
-- checks, hazards and crew board notes. Free text is sealed bytea.

CREATE TABLE construction_sites (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    name text NOT NULL CHECK (char_length(btrim(name)) BETWEEN 1 AND 120),
    status text NOT NULL CHECK (status IN ('active', 'closed')),
    customer_id uuid,
    info_enc bytea NOT NULL,
    leads jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(leads) = 'array'),
    created_by uuid NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    synthetic boolean NOT NULL
);

CREATE UNIQUE INDEX construction_sites_name ON construction_sites (tenant_id, lower(name));

-- One person's end-of-day report for one site and day.
CREATE TABLE construction_logs (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    site_id uuid NOT NULL REFERENCES construction_sites (id),
    log_date date NOT NULL,
    author_id uuid NOT NULL,
    status text NOT NULL CHECK (status IN ('draft', 'saved')),
    weather text[] NOT NULL DEFAULT '{}',
    text_enc bytea NOT NULL,
    version integer NOT NULL CHECK (version >= 1),
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    UNIQUE (tenant_id, site_id, log_date, author_id)
);

CREATE INDEX construction_logs_by_date ON construction_logs (tenant_id, log_date DESC);

-- A saved log's text as it stood before an edit. Append-only.
CREATE TABLE construction_log_revisions (
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    log_id uuid NOT NULL REFERENCES construction_logs (id),
    version integer NOT NULL CHECK (version >= 1),
    weather text[] NOT NULL DEFAULT '{}',
    text_enc bytea NOT NULL,
    edited_by uuid NOT NULL,
    edited_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    PRIMARY KEY (tenant_id, log_id, version)
);

CREATE TABLE construction_checks (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    site_id uuid NOT NULL REFERENCES construction_sites (id),
    check_date date NOT NULL,
    by_id uuid NOT NULL,
    talk_held boolean NOT NULL,
    incident text NOT NULL CHECK (incident IN ('none', 'close_call', 'first_aid', 'injury', 'damage')),
    text_enc bytea NOT NULL,
    created_at timestamptz NOT NULL,
    synthetic boolean NOT NULL
);

CREATE INDEX construction_checks_by_date ON construction_checks (tenant_id, check_date DESC);

CREATE TABLE construction_hazards (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    check_id uuid NOT NULL REFERENCES construction_checks (id),
    site_id uuid NOT NULL REFERENCES construction_sites (id),
    kind text NOT NULL CHECK (char_length(btrim(kind)) BETWEEN 1 AND 80),
    custom boolean NOT NULL,
    position smallint NOT NULL CHECK (position >= 0),
    severity text NOT NULL CHECK (severity IN ('low', 'medium', 'high')),
    action_enc bytea,
    status text NOT NULL CHECK (status IN ('present', 'cleared')),
    by_id uuid NOT NULL,
    created_at timestamptz NOT NULL,
    cleared_by uuid,
    cleared_at timestamptz,
    synthetic boolean NOT NULL,
    CHECK ((status = 'cleared') = (cleared_by IS NOT NULL AND cleared_at IS NOT NULL))
);

CREATE INDEX construction_hazards_present ON construction_hazards (tenant_id, site_id) WHERE status = 'present';

-- A note on the crew board. No site means every site.
CREATE TABLE construction_notes (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    site_id uuid REFERENCES construction_sites (id),
    text_enc bytea NOT NULL,
    posted_by uuid NOT NULL,
    posted_at timestamptz NOT NULL,
    removed_by uuid,
    removed_at timestamptz,
    synthetic boolean NOT NULL,
    CHECK ((removed_by IS NULL) = (removed_at IS NULL))
);

ALTER TABLE construction_sites ENABLE ROW LEVEL SECURITY;
ALTER TABLE construction_sites FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON construction_sites FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

ALTER TABLE construction_logs ENABLE ROW LEVEL SECURITY;
ALTER TABLE construction_logs FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON construction_logs FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

ALTER TABLE construction_log_revisions ENABLE ROW LEVEL SECURITY;
ALTER TABLE construction_log_revisions FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON construction_log_revisions FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

ALTER TABLE construction_checks ENABLE ROW LEVEL SECURITY;
ALTER TABLE construction_checks FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON construction_checks FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

ALTER TABLE construction_hazards ENABLE ROW LEVEL SECURITY;
ALTER TABLE construction_hazards FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON construction_hazards FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

ALTER TABLE construction_notes ENABLE ROW LEVEL SECURITY;
ALTER TABLE construction_notes FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON construction_notes FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

-- Nothing is deleted. Revisions and checks are append-only; a hazard may
-- only be cleared and a note only removed.
GRANT SELECT, INSERT ON construction_sites TO newmill_app;
GRANT UPDATE (name, status, customer_id, info_enc, leads, updated_at) ON construction_sites TO newmill_app;
GRANT SELECT, INSERT ON construction_logs TO newmill_app;
GRANT UPDATE (status, weather, text_enc, version, updated_at) ON construction_logs TO newmill_app;
GRANT SELECT, INSERT ON construction_log_revisions TO newmill_app;
GRANT SELECT, INSERT ON construction_checks TO newmill_app;
GRANT SELECT, INSERT ON construction_hazards TO newmill_app;
GRANT UPDATE (status, cleared_by, cleared_at) ON construction_hazards TO newmill_app;
GRANT SELECT, INSERT ON construction_notes TO newmill_app;
GRANT UPDATE (removed_by, removed_at) ON construction_notes TO newmill_app;
