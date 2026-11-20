-- 1005: the format of a note, its appointment and when it was signed (adopted by Progress Notes). client_notes stays insert-only.
ALTER TABLE client_notes
    ADD COLUMN format text NOT NULL DEFAULT 'free' CONSTRAINT client_notes_format_known CHECK (format IN ('free', 'soap', 'dap', 'birp')),
    ADD COLUMN appointment_id uuid,
    ADD COLUMN signed_at timestamptz;
