REVOKE UPDATE (erased_by_job, file_erased_at) ON documents FROM newmill_app;
ALTER TABLE documents DROP CONSTRAINT documents_file_erased_check;
-- A row a job erased cannot be kept without its column; the owner drops
-- them across every business, then RLS is forced again.
ALTER TABLE documents NO FORCE ROW LEVEL SECURITY;
DELETE FROM documents WHERE erased_by_job IS NOT NULL;
ALTER TABLE documents FORCE ROW LEVEL SECURITY;
ALTER TABLE documents DROP CONSTRAINT documents_erased_check;
ALTER TABLE documents ADD CONSTRAINT documents_erased_check CHECK (
    (erased_at IS NULL) = (erased_by IS NULL)
    AND (erased_at IS NULL OR title = 'Erased document'));
ALTER TABLE documents DROP COLUMN file_erased_at;
ALTER TABLE documents DROP COLUMN erased_by_job;
