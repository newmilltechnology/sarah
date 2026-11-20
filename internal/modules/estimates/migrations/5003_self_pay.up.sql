-- Whether a claim will be filed for a client. A stopgap until the claims
-- module publishes ClaimsWillBeFiled; no row means self-pay. client_ref
-- names a Client Record client by value only, with no REFERENCES clause.
CREATE TABLE client_self_pay (
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    client_ref uuid NOT NULL,
    self_pay boolean NOT NULL,
    synthetic boolean NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, client_ref)
);

ALTER TABLE client_self_pay ENABLE ROW LEVEL SECURITY;
ALTER TABLE client_self_pay FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON client_self_pay FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON client_self_pay TO newmill_app;
