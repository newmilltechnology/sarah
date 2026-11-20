CREATE TABLE telehealth_visits (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    -- appointment_id names a Scheduling appointment by value only. This
    -- module must not depend on Scheduling at the database level, so this
    -- column deliberately has no REFERENCES clause.
    appointment_id uuid NOT NULL,
    clinician_id uuid NOT NULL REFERENCES users (id),
    provider text NOT NULL CHECK (length(provider) BETWEEN 1 AND 40),
    provider_room text CHECK (provider_room IS NULL OR length(provider_room) BETWEEN 1 AND 200),
    status text NOT NULL CHECK (status IN ('scheduled', 'waiting', 'in_progress', 'ended', 'expired', 'cancelled')),
    opened_at timestamptz,
    ended_at timestamptz,
    CHECK (ended_at IS NULL OR opened_at IS NULL OR ended_at >= opened_at),
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- One appointment has at most one live visit.
CREATE UNIQUE INDEX telehealth_visits_one_live
    ON telehealth_visits (tenant_id, appointment_id)
    WHERE status IN ('scheduled', 'waiting', 'in_progress');

CREATE INDEX telehealth_visits_tenant_clinician
    ON telehealth_visits (tenant_id, clinician_id, created_at);

ALTER TABLE telehealth_visits ENABLE ROW LEVEL SECURITY;
ALTER TABLE telehealth_visits FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON telehealth_visits FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON telehealth_visits TO newmill_app;
