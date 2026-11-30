-- Property step 6 (plan v2): a resident is a customer record. Their names,
-- addresses and consents now live in the customers module; this table
-- keeps only the property's own index of which customers are residents
-- (its id is the customer's), with archived and erased, so the leases,
-- ledger and requests keep their links inside this module. No foreign key
-- reaches the customers module's tables.
--
-- Rows made before this step have no customer record: they keep their
-- links and lose their names. Every row is synthetic.

DROP INDEX IF EXISTS property_residents_tenant_name_idx;
ALTER TABLE property_residents DROP CONSTRAINT IF EXISTS property_residents_erased_check;
ALTER TABLE property_residents
    DROP COLUMN first_name,
    DROP COLUMN last_name,
    DROP COLUMN email,
    DROP COLUMN phone,
    DROP COLUMN email_ok,
    DROP COLUMN sms_ok;
ALTER TABLE property_residents ADD CONSTRAINT property_residents_erased_check CHECK (
    erased_at IS NULL OR archived_at IS NOT NULL);
CREATE INDEX property_residents_tenant_created_idx ON property_residents (tenant_id, created_at);
