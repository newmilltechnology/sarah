-- 62001 swim: a swim school's programme (levels and their skills), its
-- swimmers, their skill marks and their level moves. Customers are named
-- by id only, with no foreign key to the customers module's tables; names
-- and contact details stay there. No health information.

CREATE TABLE swim_programmes (
    tenant_id uuid PRIMARY KEY REFERENCES tenants (id),
    version integer NOT NULL CHECK (version >= 1),
    updated_by uuid NOT NULL,
    updated_at timestamptz NOT NULL,
    synthetic boolean NOT NULL
);

CREATE TABLE swim_levels (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES swim_programmes (tenant_id),
    position integer NOT NULL CHECK (position BETWEEN 0 AND 999),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 80),
    ratio integer NOT NULL CHECK (ratio BETWEEN 0 AND 20),
    active boolean NOT NULL,
    synthetic boolean NOT NULL,
    UNIQUE (tenant_id, id)
);

CREATE TABLE swim_skills (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL,
    level_id uuid NOT NULL,
    position integer NOT NULL CHECK (position BETWEEN 0 AND 999),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 80),
    active boolean NOT NULL,
    synthetic boolean NOT NULL,
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, level_id) REFERENCES swim_levels (tenant_id, id)
);

CREATE TABLE swim_swimmers (
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    customer_id uuid NOT NULL,
    level_id uuid NOT NULL,
    guardians uuid[] NOT NULL CHECK (cardinality(guardians) <= 4),
    version integer NOT NULL CHECK (version >= 1),
    updated_by uuid NOT NULL,
    updated_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    PRIMARY KEY (tenant_id, customer_id),
    FOREIGN KEY (tenant_id, level_id) REFERENCES swim_levels (tenant_id, id)
);
CREATE INDEX swim_swimmers_guardians ON swim_swimmers USING gin (guardians);

CREATE TABLE swim_marks (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL,
    customer_id uuid NOT NULL,
    skill_id uuid NOT NULL,
    mark text NOT NULL CHECK (mark IN ('not_yet', 'working', 'achieved')),
    marked_by uuid NOT NULL,
    marked_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    FOREIGN KEY (tenant_id, customer_id) REFERENCES swim_swimmers (tenant_id, customer_id),
    FOREIGN KEY (tenant_id, skill_id) REFERENCES swim_skills (tenant_id, id)
);
CREATE INDEX swim_marks_swimmer ON swim_marks (tenant_id, customer_id, marked_at);

CREATE TABLE swim_moves (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL,
    customer_id uuid NOT NULL,
    kind text NOT NULL CHECK (kind IN ('placed', 'up')),
    from_level uuid,
    to_level uuid NOT NULL,
    moved_by uuid NOT NULL,
    moved_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    FOREIGN KEY (tenant_id, customer_id) REFERENCES swim_swimmers (tenant_id, customer_id),
    FOREIGN KEY (tenant_id, to_level) REFERENCES swim_levels (tenant_id, id),
    FOREIGN KEY (tenant_id, from_level) REFERENCES swim_levels (tenant_id, id)
);
CREATE INDEX swim_moves_swimmer ON swim_moves (tenant_id, customer_id, moved_at);

ALTER TABLE swim_programmes ENABLE ROW LEVEL SECURITY;
ALTER TABLE swim_programmes FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON swim_programmes FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);
ALTER TABLE swim_levels ENABLE ROW LEVEL SECURITY;
ALTER TABLE swim_levels FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON swim_levels FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);
ALTER TABLE swim_skills ENABLE ROW LEVEL SECURITY;
ALTER TABLE swim_skills FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON swim_skills FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);
ALTER TABLE swim_swimmers ENABLE ROW LEVEL SECURITY;
ALTER TABLE swim_swimmers FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON swim_swimmers FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);
ALTER TABLE swim_marks ENABLE ROW LEVEL SECURITY;
ALTER TABLE swim_marks FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON swim_marks FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);
ALTER TABLE swim_moves ENABLE ROW LEVEL SECURITY;
ALTER TABLE swim_moves FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON swim_moves FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

-- The programme and swimmers are updated in place; marks and moves are
-- only ever added. Nothing is removed.
GRANT SELECT, INSERT, UPDATE ON swim_programmes, swim_levels, swim_skills, swim_swimmers TO newmill_app;
GRANT SELECT, INSERT ON swim_marks, swim_moves TO newmill_app;
