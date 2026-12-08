-- 42001 inspections: the module's records (internal/recordkit). Every
-- field but the date, end date, whole number and reference is sealed in
-- fields_enc. Nothing is deleted.

CREATE TABLE inspections_records (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    kind text NOT NULL CHECK (kind ~ '^[a-z][a-z0-9]{1,30}$'),
    parent_id uuid REFERENCES inspections_records (id),
    ref_type text NOT NULL DEFAULT '' CHECK (char_length(ref_type) <= 64),
    ref_id uuid,
    status text NOT NULL CHECK (status ~ '^[a-z][a-z0-9_]{0,30}$'),
    day date,
    day_end date,
    qty bigint NOT NULL DEFAULT 0,
    fields_enc bytea NOT NULL,
    version integer NOT NULL CHECK (version >= 1),
    created_by uuid NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    CHECK ((ref_type = '') = (ref_id IS NULL)),
    CHECK (day_end IS NULL OR (day IS NOT NULL AND day_end >= day))
);

CREATE INDEX inspections_records_by_kind ON inspections_records (tenant_id, kind, parent_id, day);
CREATE INDEX inspections_records_by_ref ON inspections_records (tenant_id, ref_type, ref_id);

ALTER TABLE inspections_records ENABLE ROW LEVEL SECURITY;
ALTER TABLE inspections_records FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON inspections_records FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

-- No delete: a record is moved to a closing status instead.
GRANT SELECT, INSERT ON inspections_records TO newmill_app;
GRANT UPDATE (ref_type, ref_id, status, day, day_end, qty, fields_enc, version, updated_at) ON inspections_records TO newmill_app;
