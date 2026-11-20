-- 1004 client notes: clinical session notes in the chart. A note is final
-- once saved: the app role may insert and read, never update or delete. A
-- correction is a new note of kind addendum that names the note it amends.
-- The text of a note is sealed with the field key (AES-GCM, fieldcrypt),
-- bound to its clinic, client and id.
CREATE TABLE client_notes (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    client_id uuid NOT NULL REFERENCES clients (id),
    author_user_id uuid NOT NULL REFERENCES users (id),
    kind text NOT NULL CHECK (kind IN ('session', 'addendum')),
    amends_note_id uuid REFERENCES client_notes (id),
    session_date date NOT NULL,
    body_enc bytea NOT NULL,
    created_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    CONSTRAINT client_notes_addendum_names_note CHECK ((kind = 'addendum') = (amends_note_id IS NOT NULL))
);

CREATE INDEX client_notes_by_client ON client_notes (tenant_id, client_id, created_at);

ALTER TABLE client_notes ENABLE ROW LEVEL SECURITY;
ALTER TABLE client_notes FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON client_notes FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON client_notes TO newmill_app;
