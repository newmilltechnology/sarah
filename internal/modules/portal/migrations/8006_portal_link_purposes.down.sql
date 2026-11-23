-- 8006 down, as far as it goes: only intake links fit the 8002 shape. A
-- link of any other purpose, or one with no ref, makes this fail rather
-- than lose rows; nothing here deletes a row. The owner changes the links
-- of every clinic at once, so row level security is not forced until the
-- end (as 0009 does).
ALTER TABLE portal_links NO FORCE ROW LEVEL SECURITY;

ALTER INDEX portal_links_by_subject RENAME TO portal_links_by_client;

ALTER TABLE portal_links DROP COLUMN verify;

ALTER TABLE portal_links DROP CONSTRAINT portal_links_purpose_check;
UPDATE portal_links SET purpose = 'intake' WHERE purpose = 'portal.intake';
ALTER TABLE portal_links ADD CONSTRAINT portal_links_purpose_check CHECK (purpose IN ('intake'));

-- Checking the restored foreign key reads portal_forms across clinics too.
ALTER TABLE portal_forms NO FORCE ROW LEVEL SECURITY;
ALTER TABLE portal_links ADD CONSTRAINT portal_links_form_id_fkey FOREIGN KEY (ref_id) REFERENCES portal_forms (id);
ALTER TABLE portal_forms FORCE ROW LEVEL SECURITY;
ALTER TABLE portal_links ALTER COLUMN ref_id SET NOT NULL;
ALTER TABLE portal_links RENAME COLUMN ref_id TO form_id;
ALTER TABLE portal_links RENAME COLUMN subject_id TO client_id;

ALTER TABLE portal_links FORCE ROW LEVEL SECURITY;
