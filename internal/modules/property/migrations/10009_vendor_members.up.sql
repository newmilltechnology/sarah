-- Vendor members: the vendor-role users who sign in for an approved
-- vendor and see only that vendor's jobs. A user works for one vendor at a
-- time; a removal is kept, not deleted.
CREATE TABLE property_vendor_members (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    vendor_id uuid NOT NULL,
    user_id uuid NOT NULL REFERENCES users (id),
    created_by uuid REFERENCES users (id),
    removed_at timestamptz,
    synthetic boolean NOT NULL CHECK (synthetic),
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, vendor_id) REFERENCES property_vendors (tenant_id, id)
);

CREATE UNIQUE INDEX property_vendor_members_current_idx ON property_vendor_members (tenant_id, user_id) WHERE removed_at IS NULL;
CREATE INDEX property_vendor_members_vendor_idx ON property_vendor_members (tenant_id, vendor_id);

ALTER TABLE property_vendor_members ENABLE ROW LEVEL SECURITY;
ALTER TABLE property_vendor_members FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON property_vendor_members FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON property_vendor_members TO newmill_app;

