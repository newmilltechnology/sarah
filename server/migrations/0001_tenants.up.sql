CREATE TABLE tenants (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL,
    hipaa_covered boolean NOT NULL DEFAULT true,
    switches jsonb NOT NULL,
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
