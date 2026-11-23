-- Going back fails while any portal signature exists (signer_user_id can no
-- longer be made NOT NULL): signatures are never deleted.
DROP INDEX forms_signatures_portal_link;
ALTER TABLE forms_signatures DROP CONSTRAINT forms_signatures_signer;
ALTER TABLE forms_signatures DROP CONSTRAINT forms_signatures_identity_check_check;
ALTER TABLE forms_signatures ADD CONSTRAINT forms_signatures_identity_check_check
    CHECK (identity_check IN ('staff_session'));
ALTER TABLE forms_signatures DROP CONSTRAINT forms_signatures_signer_kind_check;
ALTER TABLE forms_signatures ADD CONSTRAINT forms_signatures_signer_kind_check
    CHECK (signer_kind IN ('staff', 'in_person'));
ALTER TABLE forms_signatures ALTER COLUMN signer_user_id SET NOT NULL;
ALTER TABLE forms_signatures DROP COLUMN portal_link_id;
