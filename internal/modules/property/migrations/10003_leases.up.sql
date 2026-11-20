-- Leases (P1): one unit, one or more residents. One active lease per unit.
CREATE TABLE property_leases (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    unit_id uuid NOT NULL,
    start_on date NOT NULL,
    end_on date,
    CHECK (end_on IS NULL OR end_on > start_on),
    rent_cents bigint NOT NULL CHECK (rent_cents BETWEEN 1 AND 10000000),
    deposit_cents bigint NOT NULL CHECK (deposit_cents BETWEEN 0 AND 10000000),
    currency text NOT NULL CHECK (currency = 'USD'),
    due_day integer NOT NULL CHECK (due_day BETWEEN 1 AND 28),
    status text NOT NULL CHECK (status IN ('draft', 'active', 'ended')),
    ended_on date,
    CHECK ((status = 'ended') = (ended_on IS NOT NULL)),
    created_by uuid REFERENCES users (id),
    synthetic boolean NOT NULL CHECK (synthetic),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, unit_id) REFERENCES property_units (tenant_id, id)
);

CREATE UNIQUE INDEX property_leases_one_active_per_unit
    ON property_leases (tenant_id, unit_id) WHERE status = 'active';

ALTER TABLE property_leases ENABLE ROW LEVEL SECURITY;
ALTER TABLE property_leases FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON property_leases FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON property_leases TO newmill_app;

-- The residents a lease names. Fixed when the lease is made: no UPDATE and
-- no DELETE.
CREATE TABLE property_lease_residents (
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    lease_id uuid NOT NULL,
    resident_id uuid NOT NULL,
    position integer NOT NULL CHECK (position BETWEEN 0 AND 7),
    PRIMARY KEY (tenant_id, lease_id, resident_id),
    UNIQUE (tenant_id, lease_id, position),
    FOREIGN KEY (tenant_id, lease_id) REFERENCES property_leases (tenant_id, id),
    FOREIGN KEY (tenant_id, resident_id) REFERENCES property_residents (tenant_id, id)
);

CREATE INDEX property_lease_residents_resident_idx ON property_lease_residents (tenant_id, resident_id);

ALTER TABLE property_lease_residents ENABLE ROW LEVEL SECURITY;
ALTER TABLE property_lease_residents FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON property_lease_residents FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON property_lease_residents TO newmill_app;
