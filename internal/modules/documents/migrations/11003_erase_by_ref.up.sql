-- A pending document has no upload id, yet an upload for it may be in
-- flight; erasing it erases that upload through the core by its ref
-- (uploads.Service.EraseRef). file_erased_at now records that the core
-- erased every upload of an erased document, with or without an upload id.
ALTER TABLE documents DROP CONSTRAINT documents_file_erased_check;
ALTER TABLE documents ADD CONSTRAINT documents_file_erased_check CHECK (file_erased_at IS NULL OR erased_at IS NOT NULL);
