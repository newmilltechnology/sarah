ALTER TABLE property_request_media DROP CONSTRAINT property_request_media_erased_check;
ALTER TABLE property_request_media DROP COLUMN erased_at;

REVOKE UPDATE (title, sha256, content_enc, erased_at) ON property_documents FROM newmill_app;
ALTER TABLE property_documents DROP CONSTRAINT property_documents_erased_check;
ALTER TABLE property_documents DROP CONSTRAINT property_documents_sha256_check;
ALTER TABLE property_documents ADD CONSTRAINT property_documents_sha256_check CHECK (sha256 ~ '^[0-9a-f]{64}$');
ALTER TABLE property_documents ALTER COLUMN content_enc SET NOT NULL;
ALTER TABLE property_documents DROP COLUMN erased_at;

ALTER TABLE property_residents DROP CONSTRAINT property_residents_erased_check;
ALTER TABLE property_residents DROP COLUMN erased_at;
