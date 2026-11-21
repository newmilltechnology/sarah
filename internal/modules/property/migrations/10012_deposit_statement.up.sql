-- Move-out deposit statement: itemized deductions from a lease's security
-- deposit, and the settlement that applies the deposit to the ledger once
-- the lease has ended. P1: the statement is about a resident's tenancy.
-- Descriptions name the work, never a person, so they stay after a former
-- resident is erased, with the rest of the unit's nameless history.
CREATE TABLE property_deposit_items (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    lease_id uuid NOT NULL,
    description text NOT NULL CHECK (char_length(description) BETWEEN 1 AND 200),
    amount_cents bigint NOT NULL CHECK (amount_cents > 0 AND amount_cents <= 10000000),
    currency text NOT NULL CHECK (currency = 'USD'),
    voided boolean NOT NULL DEFAULT false,
    created_by uuid REFERENCES users (id),
    synthetic boolean NOT NULL CHECK (synthetic),
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, lease_id) REFERENCES property_leases (tenant_id, id)
);

CREATE INDEX property_deposit_items_lease_idx ON property_deposit_items (tenant_id, lease_id, created_at);

ALTER TABLE property_deposit_items ENABLE ROW LEVEL SECURITY;
ALTER TABLE property_deposit_items FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON property_deposit_items FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON property_deposit_items TO newmill_app;
GRANT UPDATE (voided) ON property_deposit_items TO newmill_app;

CREATE TABLE property_deposit_settlements (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    lease_id uuid NOT NULL,
    settled_on date NOT NULL,
    held_cents bigint NOT NULL CHECK (held_cents >= 0),
    deductions_cents bigint NOT NULL CHECK (deductions_cents >= 0),
    currency text NOT NULL CHECK (currency = 'USD'),
    charge_id uuid,
    created_by uuid REFERENCES users (id),
    synthetic boolean NOT NULL CHECK (synthetic),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, lease_id),
    CHECK ((charge_id IS NULL) = (held_cents = deductions_cents)),
    FOREIGN KEY (tenant_id, lease_id) REFERENCES property_leases (tenant_id, id)
);

ALTER TABLE property_deposit_settlements ENABLE ROW LEVEL SECURITY;
ALTER TABLE property_deposit_settlements FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON property_deposit_settlements FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON property_deposit_settlements TO newmill_app;
