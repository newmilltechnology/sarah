-- 8006 portal link purposes (Work Order 000202): a link is for one subject
-- and one registered purpose, "<module>.<name>", not for intake alone. The
-- client becomes the subject and the form becomes an optional ref. The ref
-- loses its foreign key to portal_forms: a foreign key check bypasses row
-- level security, so the purpose that owns the ref checks it within the
-- tenant before a link is made (intake: the form belongs to the clinic). Each
-- link keeps the verifier its purpose asked for when it was made. The
-- tenant policy and the grants stay as 8002 made them.
ALTER TABLE portal_links RENAME COLUMN client_id TO subject_id;
ALTER TABLE portal_links RENAME COLUMN form_id TO ref_id;
ALTER TABLE portal_links ALTER COLUMN ref_id DROP NOT NULL;
ALTER TABLE portal_links DROP CONSTRAINT portal_links_form_id_fkey;

ALTER TABLE portal_links DROP CONSTRAINT portal_links_purpose_check;
-- The owner renames the purpose in every clinic at once, so row level
-- security is not forced for this one statement (as 0009 does).
ALTER TABLE portal_links NO FORCE ROW LEVEL SECURITY;
UPDATE portal_links SET purpose = 'portal.intake' WHERE purpose = 'intake';
ALTER TABLE portal_links FORCE ROW LEVEL SECURITY;
ALTER TABLE portal_links ADD CONSTRAINT portal_links_purpose_check
    CHECK (purpose ~ '^[a-z][a-z0-9]{1,30}\.[a-z][a-z0-9_]{1,40}$');

ALTER TABLE portal_links ADD COLUMN verify text NOT NULL DEFAULT 'birth_date'
    CONSTRAINT portal_links_verify_check CHECK (verify IN ('none', 'birth_date'));

ALTER INDEX portal_links_by_client RENAME TO portal_links_by_subject;
