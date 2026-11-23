-- 3002 progress note drafts: a clinician's progress note while they write
-- it. A draft is its author's alone (the Go service shows and changes it
-- only for them). Signing is one transaction: the final note is inserted
-- into client_notes (insert-only, Client Record 1004 and 1005) with the
-- draft's id, then the draft is marked signed with signed_note_id set and
-- its text emptied, so one sealed copy remains. Discarding marks the draft
-- discarded and empties its text; nothing is ever deleted. A signed or
-- discarded draft cannot change again. The text is sealed with the field
-- key (fieldcrypt), bound to its clinic, client and id under the prefix
-- "progress_note_drafts.body_enc:". appointment_id has no foreign key
-- because appointments belong to the Scheduling module.
CREATE TABLE progress_note_drafts (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    client_id uuid NOT NULL REFERENCES clients (id),
    author_user_id uuid NOT NULL REFERENCES users (id),
    kind text NOT NULL CHECK (kind IN ('session', 'addendum')),
    amends_note_id uuid REFERENCES client_notes (id),
    format text NOT NULL CHECK (format IN ('free', 'soap', 'dap', 'birp')),
    appointment_id uuid,
    session_date date NOT NULL,
    body_enc bytea NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz,
    signed_at timestamptz,
    signed_note_id uuid REFERENCES client_notes (id),
    discarded_at timestamptz,
    synthetic boolean NOT NULL,
    CONSTRAINT progress_note_drafts_addendum_names_note CHECK ((kind = 'addendum') = (amends_note_id IS NOT NULL)),
    CONSTRAINT progress_note_drafts_signed_names_note CHECK ((signed_at IS NULL) = (signed_note_id IS NULL)),
    CONSTRAINT progress_note_drafts_signed_or_discarded CHECK (signed_at IS NULL OR discarded_at IS NULL),
    CONSTRAINT progress_note_drafts_closed_has_no_text CHECK ((signed_at IS NULL AND discarded_at IS NULL) OR length(body_enc) = 0)
);

CREATE INDEX progress_note_drafts_open ON progress_note_drafts (tenant_id, client_id, created_at)
    WHERE signed_at IS NULL AND discarded_at IS NULL;

ALTER TABLE progress_note_drafts ENABLE ROW LEVEL SECURITY;
ALTER TABLE progress_note_drafts FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON progress_note_drafts FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

-- A closed draft (signed or discarded) is final, and no draft changes its
-- ids, author, kind, creation time or synthetic flag.
CREATE OR REPLACE FUNCTION progress_note_drafts_guard() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.signed_at IS NOT NULL OR OLD.discarded_at IS NOT NULL THEN
        RAISE EXCEPTION 'a closed draft is final' USING ERRCODE = 'P0001';
    END IF;
    IF NEW.id IS DISTINCT FROM OLD.id OR NEW.tenant_id IS DISTINCT FROM OLD.tenant_id
        OR NEW.client_id IS DISTINCT FROM OLD.client_id OR NEW.author_user_id IS DISTINCT FROM OLD.author_user_id
        OR NEW.kind IS DISTINCT FROM OLD.kind OR NEW.amends_note_id IS DISTINCT FROM OLD.amends_note_id
        OR NEW.created_at IS DISTINCT FROM OLD.created_at OR NEW.synthetic IS DISTINCT FROM OLD.synthetic THEN
        RAISE EXCEPTION 'a draft keeps its ids' USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER progress_note_drafts_guard BEFORE UPDATE ON progress_note_drafts
    FOR EACH ROW EXECUTE FUNCTION progress_note_drafts_guard();

GRANT SELECT, INSERT, UPDATE ON progress_note_drafts TO newmill_app;
