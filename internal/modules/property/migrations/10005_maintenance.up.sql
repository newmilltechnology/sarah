-- Maintenance requests (P1).
CREATE TABLE property_requests (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    unit_id uuid NOT NULL,
    resident_id uuid,
    category text NOT NULL CHECK (category IN ('plumbing', 'electrical', 'heating_cooling', 'appliance', 'structural', 'pest', 'other')),
    priority text NOT NULL CHECK (priority IN ('low', 'normal', 'urgent')),
    summary text NOT NULL CHECK (char_length(summary) BETWEEN 1 AND 200),
    details text NOT NULL DEFAULT '' CHECK (char_length(details) <= 2000),
    status text NOT NULL CHECK (status IN ('open', 'scheduled', 'in_progress', 'done', 'cancelled')),
    scheduled_for timestamptz,
    CHECK ((status = 'scheduled') = (scheduled_for IS NOT NULL)),
    closed_at timestamptz,
    CHECK ((status IN ('done', 'cancelled')) = (closed_at IS NOT NULL)),
    created_by uuid REFERENCES users (id),
    synthetic boolean NOT NULL CHECK (synthetic),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, unit_id) REFERENCES property_units (tenant_id, id),
    FOREIGN KEY (tenant_id, resident_id) REFERENCES property_residents (tenant_id, id)
);

CREATE INDEX property_requests_open_idx ON property_requests (tenant_id, status, created_at);

ALTER TABLE property_requests ENABLE ROW LEVEL SECURITY;
ALTER TABLE property_requests FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON property_requests FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON property_requests TO newmill_app;
