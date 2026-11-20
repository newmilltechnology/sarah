-- The fee schedule of a clinic: a service code, a plain label the clinic
-- writes itself (no CPT descriptions are shipped) and the self-pay price per unit in
-- cents. appointment_type_id names, by value only, the Scheduling
-- appointment type this entry prices; Estimates does not depend on
-- Scheduling at the database level, so it has no REFERENCES clause. An
-- entry is retired by setting active false, never deleted.
CREATE TABLE fee_schedule (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    appointment_type_id uuid,
    code text NOT NULL CHECK (code ~ '^([0-9]{5}|[0-9]{4}[FTU]|[A-V][0-9]{4})$'),
    label text NOT NULL CHECK (char_length(label) BETWEEN 1 AND 200),
    price_cents bigint NOT NULL CHECK (price_cents BETWEEN 0 AND 10000000),
    default_units integer NOT NULL DEFAULT 1 CHECK (default_units BETWEEN 1 AND 99),
    active boolean NOT NULL DEFAULT true,
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX fee_schedule_one_active_code
    ON fee_schedule (tenant_id, code) WHERE active;
CREATE UNIQUE INDEX fee_schedule_one_active_type
    ON fee_schedule (tenant_id, appointment_type_id) WHERE active AND appointment_type_id IS NOT NULL;

ALTER TABLE fee_schedule ENABLE ROW LEVEL SECURITY;
ALTER TABLE fee_schedule FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON fee_schedule FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON fee_schedule TO newmill_app;
