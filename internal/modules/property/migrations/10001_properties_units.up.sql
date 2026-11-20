-- Properties and their units: business data (P0). Every table of this
-- module carries tenant_id (the customer business), row level security and
-- composite keys, so a row can only point at rows of its own tenant.
CREATE TABLE properties (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 120),
    street text NOT NULL CHECK (char_length(street) BETWEEN 1 AND 200),
    city text NOT NULL CHECK (char_length(city) BETWEEN 1 AND 100),
    region text NOT NULL DEFAULT '' CHECK (char_length(region) <= 50),
    postal_code text NOT NULL DEFAULT '' CHECK (char_length(postal_code) <= 20),
    kind text NOT NULL CHECK (kind IN ('residential', 'commercial')),
    archived_at timestamptz,
    created_by uuid REFERENCES users (id),
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id)
);

ALTER TABLE properties ENABLE ROW LEVEL SECURITY;
ALTER TABLE properties FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON properties FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON properties TO newmill_app;

CREATE TABLE property_units (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    property_id uuid NOT NULL,
    label text NOT NULL CHECK (char_length(label) BETWEEN 1 AND 40),
    bedrooms integer NOT NULL CHECK (bedrooms BETWEEN 0 AND 20),
    bathrooms integer NOT NULL CHECK (bathrooms BETWEEN 0 AND 20),
    half_baths integer NOT NULL CHECK (half_baths BETWEEN 0 AND 10),
    square_feet integer NOT NULL CHECK (square_feet BETWEEN 0 AND 1000000),
    market_rent_cents bigint NOT NULL CHECK (market_rent_cents BETWEEN 0 AND 10000000),
    currency text NOT NULL CHECK (currency = 'USD'),
    status text NOT NULL CHECK (status IN ('vacant', 'occupied', 'offline')),
    created_by uuid REFERENCES users (id),
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, property_id, label),
    FOREIGN KEY (tenant_id, property_id) REFERENCES properties (tenant_id, id)
);

ALTER TABLE property_units ENABLE ROW LEVEL SECURITY;
ALTER TABLE property_units FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON property_units FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON property_units TO newmill_app;
