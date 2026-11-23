-- Documents: files filed under any record of any module (the neutral
-- documents base module). owner_type and owner_id name that record; the
-- owning module checks it exists, and there is no foreign key into its
-- tables. The bytes are sealed in the core's upload folder
-- (internal/uploads), never here: a row keeps the upload's id once the file
-- is complete. Data class: the owner type's, P0 to P2. A row is never
-- deleted: erasing replaces its title and records who and when.
CREATE TABLE documents (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    owner_type text NOT NULL CHECK (owner_type ~ '^[a-z][a-z0-9_]{0,30}(\.[a-z][a-z0-9_]{0,30})?$'),
    owner_id text NOT NULL CHECK (owner_id ~ '^[A-Za-z0-9_-]{1,128}$'),
    title text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 200),
    content_type text NOT NULL CHECK (content_type IN
        ('image/jpeg', 'image/png', 'image/heic', 'video/mp4', 'video/quicktime', 'application/pdf')),
    size_bytes bigint NOT NULL CHECK (size_bytes BETWEEN 1 AND 536870912),
    sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    upload_id uuid,
    created_by uuid NOT NULL REFERENCES users (id),
    created_at timestamptz NOT NULL DEFAULT now(),
    erased_by uuid REFERENCES users (id),
    erased_at timestamptz,
    synthetic boolean NOT NULL CHECK (synthetic),
    CONSTRAINT documents_erased_check CHECK (
        (erased_at IS NULL) = (erased_by IS NULL)
        AND (erased_at IS NULL OR title = 'Erased document'))
);

CREATE INDEX documents_owner_idx ON documents (tenant_id, owner_type, owner_id, created_at DESC);

ALTER TABLE documents ENABLE ROW LEVEL SECURITY;
ALTER TABLE documents FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON documents FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON documents TO newmill_app;
-- Attaching the finished upload and erasing are the only changes a row may
-- take.
GRANT UPDATE (upload_id, title, erased_by, erased_at) ON documents TO newmill_app;
