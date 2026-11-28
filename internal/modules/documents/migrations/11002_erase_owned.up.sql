-- Erasing every document of one owner, by the system job of the module that
-- owns it (EraseOwned), such as the customers module erasing a customer.
-- erased_by names a user; a job has none, so erased_by_job names the job
-- instead, and exactly one of the two is set on an erased row.
-- file_erased_at records that the file's bytes were removed through the
-- core, so a rerun retries only the files not yet removed.
ALTER TABLE documents ADD COLUMN erased_by_job text CHECK (erased_by_job ~ '^[a-z][a-z0-9_]{0,39}$');
ALTER TABLE documents ADD COLUMN file_erased_at timestamptz;

ALTER TABLE documents DROP CONSTRAINT documents_erased_check;
ALTER TABLE documents ADD CONSTRAINT documents_erased_check CHECK (
    (erased_at IS NULL) = (erased_by IS NULL AND erased_by_job IS NULL)
    AND (erased_by IS NULL OR erased_by_job IS NULL)
    AND (erased_at IS NULL OR title = 'Erased document'));
ALTER TABLE documents ADD CONSTRAINT documents_file_erased_check CHECK (
    file_erased_at IS NULL OR (erased_at IS NOT NULL AND upload_id IS NOT NULL));

GRANT UPDATE (erased_by_job, file_erased_at) ON documents TO newmill_app;
