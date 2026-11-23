-- Approved vendors: outside companies the administrator approved to do
-- work (P0, business contact details only). An archived vendor stays on old
-- work items but takes no new ones. trade is one of the categories the
-- build's layers register, checked by the service, or empty.
CREATE TABLE vendors (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 120),
    trade text NOT NULL DEFAULT '' CHECK (trade = '' OR trade ~ '^[a-z][a-z0-9_]{0,39}$'),
    phone text NOT NULL DEFAULT '' CHECK (phone = '' OR phone ~ '^\+[1-9][0-9]{7,14}$'),
    email text NOT NULL DEFAULT '' CHECK (char_length(email) <= 254),
    archived_at timestamptz,
    created_by uuid REFERENCES users (id),
    synthetic boolean NOT NULL CHECK (synthetic),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id)
);

CREATE INDEX vendors_tenant_name_idx ON vendors (tenant_id, name);

ALTER TABLE vendors ENABLE ROW LEVEL SECURITY;
ALTER TABLE vendors FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON vendors FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON vendors TO newmill_app;
