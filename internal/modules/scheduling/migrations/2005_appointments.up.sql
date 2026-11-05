CREATE TABLE appointments (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    clinician_id uuid NOT NULL REFERENCES users (id),
    -- client_ref identifies a Client Record module client by value only.
    -- Scheduling must not depend on Client Record at the database level, so
    -- this column deliberately has no REFERENCES clause.
    client_ref uuid NOT NULL,
    type_id uuid NOT NULL REFERENCES appointment_types (id),
    room_id uuid,
    series_id uuid,
    starts_at timestamptz NOT NULL,
    ends_at timestamptz NOT NULL,
    CHECK (ends_at > starts_at AND ends_at - starts_at <= interval '8 hours'),
    status text NOT NULL CHECK (status IN ('booked', 'confirmed', 'cancelled', 'late_cancelled', 'no_show', 'attended')),
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX appointments_tenant_clinician_starts_at_idx
    ON appointments (tenant_id, clinician_id, starts_at);

ALTER TABLE appointments ENABLE ROW LEVEL SECURITY;
ALTER TABLE appointments FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON appointments FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON appointments TO newmill_app;
