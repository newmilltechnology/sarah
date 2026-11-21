REVOKE UPDATE (upload_id) ON property_documents FROM newmill_app;
-- The rows sent over the upload path cannot be kept without this column;
-- the owner drops them across every business, then RLS is forced again.
ALTER TABLE property_documents NO FORCE ROW LEVEL SECURITY;
DELETE FROM property_documents WHERE by_upload;
ALTER TABLE property_documents FORCE ROW LEVEL SECURITY;
ALTER TABLE property_documents DROP CONSTRAINT property_documents_upload_check;
ALTER TABLE property_documents DROP CONSTRAINT property_documents_erased_check;
ALTER TABLE property_documents ADD CONSTRAINT property_documents_erased_check CHECK (
    (erased_at IS NULL) = (content_enc IS NOT NULL) AND (erased_at IS NULL OR title = 'Erased document'));
ALTER TABLE property_documents DROP CONSTRAINT property_documents_size_bytes_check;
ALTER TABLE property_documents ADD CONSTRAINT property_documents_size_bytes_check CHECK (size_bytes BETWEEN 1 AND 5242880);
ALTER TABLE property_documents DROP COLUMN upload_id;
ALTER TABLE property_documents DROP COLUMN by_upload;
