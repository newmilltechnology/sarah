-- 22001 mileage: trips staff drive for work. Distances in tenths of the
-- business's unit; money in thousandths of its currency.

CREATE TABLE mileage_trips (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    user_id uuid NOT NULL,
    trip_date date NOT NULL,
    tenths integer NOT NULL CHECK (tenths BETWEEN 1 AND 20000),
    places_enc bytea NOT NULL,
    purpose text NOT NULL CHECK (char_length(purpose) BETWEEN 1 AND 100),
    ref_type text NOT NULL DEFAULT '' CHECK (char_length(ref_type) <= 64),
    ref_id uuid,
    status text NOT NULL CHECK (status IN ('submitted', 'paid', 'voided')),
    version integer NOT NULL CHECK (version >= 1),
    created_by uuid NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    paid_by uuid,
    paid_at timestamptz,
    paid_tenths integer NOT NULL DEFAULT 0 CHECK (paid_tenths >= 0 AND paid_tenths <= tenths),
    paid_rate integer NOT NULL DEFAULT 0 CHECK (paid_rate >= 0),
    synthetic boolean NOT NULL,
    CHECK ((ref_type = '') = (ref_id IS NULL)),
    CHECK ((status = 'paid') = (paid_by IS NOT NULL AND paid_at IS NOT NULL))
);

CREATE INDEX mileage_trips_by_date ON mileage_trips (tenant_id, trip_date);

ALTER TABLE mileage_trips ENABLE ROW LEVEL SECURITY;
ALTER TABLE mileage_trips FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON mileage_trips FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

-- No delete: a trip is voided instead.
GRANT SELECT, INSERT ON mileage_trips TO newmill_app;
GRANT UPDATE (trip_date, tenths, places_enc, purpose, ref_type, ref_id, status, version, updated_at,
    paid_by, paid_at, paid_tenths, paid_rate) ON mileage_trips TO newmill_app;
