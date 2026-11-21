-- Lease end: a former resident's personal data is erased once their leases
-- have ended, nothing is owed and the business's keep-for-N-days has
-- passed. Erasing overwrites in place (newmill_app has no DELETE): the row
-- stays so the unit's history and the ledger keep their links, with no
-- name. The checks below hold an erased row to the tombstone.

ALTER TABLE property_residents ADD COLUMN erased_at timestamptz;
ALTER TABLE property_residents ADD CONSTRAINT property_residents_erased_check CHECK (
    erased_at IS NULL OR (first_name = 'Former' AND last_name = 'resident' AND email = '' AND phone = ''
        AND NOT email_ok AND NOT sms_ok AND archived_at IS NOT NULL));

ALTER TABLE property_documents ADD COLUMN erased_at timestamptz;
ALTER TABLE property_documents ALTER COLUMN content_enc DROP NOT NULL;
ALTER TABLE property_documents DROP CONSTRAINT property_documents_sha256_check;
ALTER TABLE property_documents ADD CONSTRAINT property_documents_sha256_check CHECK (
    (erased_at IS NULL AND sha256 ~ '^[0-9a-f]{64}$') OR (erased_at IS NOT NULL AND sha256 = ''));
ALTER TABLE property_documents ADD CONSTRAINT property_documents_erased_check CHECK (
    (erased_at IS NULL) = (content_enc IS NOT NULL) AND (erased_at IS NULL OR title = 'Erased document'));
-- Only erasing changes a document.
GRANT UPDATE (title, sha256, content_enc, erased_at) ON property_documents TO newmill_app;

ALTER TABLE property_request_media ADD COLUMN erased_at timestamptz;
ALTER TABLE property_request_media ADD CONSTRAINT property_request_media_erased_check CHECK (
    erased_at IS NULL OR upload_id IS NOT NULL);
