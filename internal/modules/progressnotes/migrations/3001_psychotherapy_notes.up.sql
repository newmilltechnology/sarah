-- 3001 psychotherapy notes (P3). A clinician's notes on a private counselling
-- session, kept apart from the rest of the record. Author-only: the core
-- decision allows only the author, a clinician on the client's care team, and
-- every query filters on author_user_id as well. Each body is sealed with its
-- own random data key (body_enc), and that data key is sealed with the field
-- key (dek_enc). A note is final once saved: the app role may insert and
-- read, never update or delete; a correction is an addendum by the same
-- author. appointment_id has no foreign key: appointments belong to the
-- Scheduling module. Never part of an export of the general record.
CREATE TABLE psychotherapy_notes (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    client_id uuid NOT NULL REFERENCES clients (id),
    author_user_id uuid NOT NULL REFERENCES users (id),
    kind text NOT NULL CHECK (kind IN ('note', 'addendum')),
    amends_note_id uuid REFERENCES psychotherapy_notes (id),
    appointment_id uuid,
    session_date date NOT NULL,
    dek_enc bytea NOT NULL,
    body_enc bytea NOT NULL,
    created_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    CONSTRAINT psychotherapy_notes_addendum_names_note CHECK ((kind = 'addendum') = (amends_note_id IS NOT NULL))
);

CREATE INDEX psychotherapy_notes_by_author ON psychotherapy_notes (tenant_id, author_user_id, client_id, created_at);

ALTER TABLE psychotherapy_notes ENABLE ROW LEVEL SECURITY;
ALTER TABLE psychotherapy_notes FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON psychotherapy_notes FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON psychotherapy_notes TO newmill_app;
