-- The personal columns come back holding the tombstone: the customer
-- records they moved to are not copied back.
DROP INDEX IF EXISTS property_residents_tenant_created_idx;
ALTER TABLE property_residents DROP CONSTRAINT IF EXISTS property_residents_erased_check;
ALTER TABLE property_residents
    ADD COLUMN first_name text NOT NULL DEFAULT 'Former' CHECK (char_length(first_name) BETWEEN 1 AND 80),
    ADD COLUMN last_name text NOT NULL DEFAULT 'resident' CHECK (char_length(last_name) BETWEEN 1 AND 80),
    ADD COLUMN email text NOT NULL DEFAULT '' CHECK (char_length(email) <= 254),
    ADD COLUMN phone text NOT NULL DEFAULT '' CHECK (phone = '' OR phone ~ '^\+[1-9][0-9]{7,14}$'),
    ADD COLUMN email_ok boolean NOT NULL DEFAULT false,
    ADD COLUMN sms_ok boolean NOT NULL DEFAULT false;
ALTER TABLE property_residents ADD CHECK (NOT email_ok OR email <> '');
ALTER TABLE property_residents ADD CHECK (NOT sms_ok OR phone <> '');
ALTER TABLE property_residents ADD CONSTRAINT property_residents_erased_check CHECK (
    erased_at IS NULL OR (first_name = 'Former' AND last_name = 'resident' AND email = '' AND phone = ''
        AND NOT email_ok AND NOT sms_ok AND archived_at IS NOT NULL));
CREATE INDEX property_residents_tenant_name_idx ON property_residents (tenant_id, last_name, first_name);
