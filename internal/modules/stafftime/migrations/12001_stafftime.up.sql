-- 12001 staff time: punches, punch edits, timesheets, payroll refs and
-- export records. Hours only: no pay rate, wage, tax or identity number.

-- A punch is one stretch of work, stamped by the server clock. It belongs
-- to the day of its clock-in in the business time zone. At most one punch
-- per user is open.
CREATE TABLE stafftime_punches (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    user_id uuid NOT NULL,
    clock_in timestamptz NOT NULL,
    clock_out timestamptz CHECK (clock_out IS NULL OR (clock_out > clock_in AND clock_out - clock_in <= interval '7 days')),
    source text NOT NULL CHECK (source IN ('self', 'admin')),
    note text NOT NULL DEFAULT '' CHECK (char_length(note) <= 280),
    edited boolean NOT NULL DEFAULT false,
    created_by uuid NOT NULL,
    created_at timestamptz NOT NULL,
    synthetic boolean NOT NULL
);

CREATE UNIQUE INDEX stafftime_punches_one_open ON stafftime_punches (tenant_id, user_id) WHERE clock_out IS NULL;
CREATE INDEX stafftime_punches_by_time ON stafftime_punches (tenant_id, clock_in);

-- An administrator's change to a punch: the old and new times and a reason.
-- Append-only.
CREATE TABLE stafftime_punch_edits (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    punch_id uuid NOT NULL REFERENCES stafftime_punches (id),
    edited_by uuid NOT NULL,
    edited_at timestamptz NOT NULL,
    reason text NOT NULL CHECK (char_length(btrim(reason)) BETWEEN 1 AND 280),
    old_in timestamptz NOT NULL,
    old_out timestamptz,
    new_in timestamptz NOT NULL,
    new_out timestamptz NOT NULL CHECK (new_out > new_in),
    synthetic boolean NOT NULL
);

CREATE INDEX stafftime_punch_edits_by_punch ON stafftime_punch_edits (tenant_id, punch_id);

-- A timesheet's state for one user and pay period. No row means open.
CREATE TABLE stafftime_timesheets (
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    user_id uuid NOT NULL,
    period_start date NOT NULL,
    period_end date NOT NULL CHECK (period_end >= period_start),
    status text NOT NULL CHECK (status IN ('open', 'submitted', 'approved')),
    submitted_at timestamptz,
    approved_by uuid,
    approved_at timestamptz,
    reopen_reason text NOT NULL DEFAULT '' CHECK (char_length(reopen_reason) <= 280),
    updated_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    PRIMARY KEY (tenant_id, user_id, period_start),
    CHECK (status = 'open' OR submitted_at IS NOT NULL),
    CHECK ((status = 'approved') = (approved_by IS NOT NULL AND approved_at IS NOT NULL))
);

-- The employee id the payroll system knows a user by.
CREATE TABLE stafftime_people (
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    user_id uuid NOT NULL,
    payroll_ref text CHECK (payroll_ref ~ '^[A-Za-z0-9_-]{1,64}$'),
    updated_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    PRIMARY KEY (tenant_id, user_id)
);

-- One export file built and downloaded. The bytes are not kept; each
-- download rebuilds them from the approved timesheets.
CREATE TABLE stafftime_exports (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    period_start date NOT NULL,
    period_end date NOT NULL CHECK (period_end >= period_start),
    created_by uuid NOT NULL,
    created_at timestamptz NOT NULL,
    rows integer NOT NULL CHECK (rows >= 0),
    sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    reexport_of uuid REFERENCES stafftime_exports (id),
    synthetic boolean NOT NULL
);

ALTER TABLE stafftime_punches ENABLE ROW LEVEL SECURITY;
ALTER TABLE stafftime_punches FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON stafftime_punches FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

ALTER TABLE stafftime_punch_edits ENABLE ROW LEVEL SECURITY;
ALTER TABLE stafftime_punch_edits FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON stafftime_punch_edits FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

ALTER TABLE stafftime_timesheets ENABLE ROW LEVEL SECURITY;
ALTER TABLE stafftime_timesheets FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON stafftime_timesheets FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

ALTER TABLE stafftime_people ENABLE ROW LEVEL SECURITY;
ALTER TABLE stafftime_people FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON stafftime_people FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

ALTER TABLE stafftime_exports ENABLE ROW LEVEL SECURITY;
ALTER TABLE stafftime_exports FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON stafftime_exports FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

-- The app may change a punch's times, note and edited mark only; edits and
-- exports are append-only; nothing is deleted.
GRANT SELECT, INSERT ON stafftime_punches TO newmill_app;
GRANT UPDATE (clock_in, clock_out, note, edited) ON stafftime_punches TO newmill_app;
GRANT SELECT, INSERT ON stafftime_punch_edits TO newmill_app;
GRANT SELECT, INSERT ON stafftime_timesheets TO newmill_app;
GRANT UPDATE (period_end, status, submitted_at, approved_by, approved_at, reopen_reason, updated_at) ON stafftime_timesheets TO newmill_app;
GRANT SELECT, INSERT ON stafftime_people TO newmill_app;
GRANT UPDATE (payroll_ref, updated_at) ON stafftime_people TO newmill_app;
GRANT SELECT, INSERT ON stafftime_exports TO newmill_app;
