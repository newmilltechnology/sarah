CREATE TABLE client_contact_prefs (
    client_id uuid PRIMARY KEY REFERENCES clients (id),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    allow_email boolean NOT NULL DEFAULT false,
    allow_sms boolean NOT NULL DEFAULT false,
    allow_voicemail boolean NOT NULL DEFAULT false,
    synthetic boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE client_contact_prefs ENABLE ROW LEVEL SECURITY;
ALTER TABLE client_contact_prefs FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON client_contact_prefs FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON client_contact_prefs TO newmill_app;
