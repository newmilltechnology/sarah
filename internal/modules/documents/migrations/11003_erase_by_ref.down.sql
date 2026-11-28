-- Rows with no upload lose file_erased_at, across every business, so the
-- owner lifts forced RLS for the update and forces it again.
ALTER TABLE documents NO FORCE ROW LEVEL SECURITY;
UPDATE documents SET file_erased_at = NULL WHERE upload_id IS NULL;
ALTER TABLE documents FORCE ROW LEVEL SECURITY;
ALTER TABLE documents DROP CONSTRAINT documents_file_erased_check;
ALTER TABLE documents ADD CONSTRAINT documents_file_erased_check CHECK (
    file_erased_at IS NULL OR (erased_at IS NOT NULL AND upload_id IS NOT NULL));
