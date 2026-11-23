-- Portal signers (forms.sign): a person signs on their own device through a
-- single-use portal link. Their signature has no staff user; it names the
-- link instead. portal_link_id is a plain column, not a reference: the
-- portal's links are another module's table.
ALTER TABLE forms_signatures ADD COLUMN portal_link_id uuid;
ALTER TABLE forms_signatures ALTER COLUMN signer_user_id DROP NOT NULL;

ALTER TABLE forms_signatures DROP CONSTRAINT forms_signatures_signer_kind_check;
ALTER TABLE forms_signatures ADD CONSTRAINT forms_signatures_signer_kind_check
    CHECK (signer_kind IN ('staff', 'in_person', 'portal'));
ALTER TABLE forms_signatures DROP CONSTRAINT forms_signatures_identity_check_check;
ALTER TABLE forms_signatures ADD CONSTRAINT forms_signatures_identity_check_check
    CHECK (identity_check IN ('staff_session', 'portal_link', 'portal_link_birth_date'));

-- A staff or in-person signature names the staff user and no link; a portal
-- signature names the link and no staff user.
ALTER TABLE forms_signatures ADD CONSTRAINT forms_signatures_signer CHECK (
    (signer_kind IN ('staff', 'in_person') AND signer_user_id IS NOT NULL AND portal_link_id IS NULL
        AND identity_check = 'staff_session')
    OR (signer_kind = 'portal' AND signer_user_id IS NULL AND portal_link_id IS NOT NULL
        AND identity_check IN ('portal_link', 'portal_link_birth_date')));

-- One signature per portal link.
CREATE UNIQUE INDEX forms_signatures_portal_link ON forms_signatures (tenant_id, portal_link_id)
    WHERE portal_link_id IS NOT NULL;
