-- Documents sent over the core's upload path (internal/uploads), such as a
-- signed lease scanned to one PDF. The bytes are sealed in the core's upload
-- folder, not here: such a row never holds content_enc, and keeps the
-- upload's id once the file is complete. Up to 50 MiB, PDF or image only.
ALTER TABLE property_documents ADD COLUMN by_upload boolean NOT NULL DEFAULT false;
ALTER TABLE property_documents ADD COLUMN upload_id uuid;

ALTER TABLE property_documents DROP CONSTRAINT property_documents_size_bytes_check;
ALTER TABLE property_documents ADD CONSTRAINT property_documents_size_bytes_check CHECK (
    size_bytes >= 1 AND size_bytes <= CASE WHEN by_upload THEN 52428800 ELSE 5242880 END);

ALTER TABLE property_documents DROP CONSTRAINT property_documents_erased_check;
ALTER TABLE property_documents ADD CONSTRAINT property_documents_erased_check CHECK (
    (erased_at IS NULL OR title = 'Erased document')
    AND (by_upload OR (erased_at IS NULL) = (content_enc IS NOT NULL)));

ALTER TABLE property_documents ADD CONSTRAINT property_documents_upload_check CHECK (
    (NOT by_upload AND upload_id IS NULL)
    OR (by_upload AND content_enc IS NULL AND content_type IN ('application/pdf', 'image/jpeg', 'image/png')));

-- Attaching the finished upload is the one more change a row may take.
GRANT UPDATE (upload_id) ON property_documents TO newmill_app;
