-- 5006 issued pages (Estimates module, task 744). An issued estimate or
-- superbill keeps the exact page the client was given, so a copy of it can
-- be handed over again (45 CFR 149.610(f)) without rendering it anew from
-- details that may have changed since. doc_sha256 is the hash of these
-- bytes. Like every other column, an issued page is never changed.
ALTER TABLE gfe ADD COLUMN doc_html text;
ALTER TABLE gfe ADD CONSTRAINT gfe_issued_has_page CHECK (status = 'draft' OR doc_html IS NOT NULL);

ALTER TABLE superbill ADD COLUMN doc_html text NOT NULL;
