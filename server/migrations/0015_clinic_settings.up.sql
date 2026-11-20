-- 0015 clinic settings: one value per clinic and setting key, for the
-- settings modules declare (internal/settings; Nicky, 2026-11-20). Values are
-- text, checked against the declaring module's definition before saving.
CREATE TABLE clinic_settings (
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    key text NOT NULL,
    value text NOT NULL,
    updated_at timestamptz NOT NULL,
    updated_by uuid REFERENCES users (id),
    PRIMARY KEY (tenant_id, key)
);

ALTER TABLE clinic_settings ENABLE ROW LEVEL SECURITY;
ALTER TABLE clinic_settings FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON clinic_settings FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON clinic_settings TO newmill_app;
