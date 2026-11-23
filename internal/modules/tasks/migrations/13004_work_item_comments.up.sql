-- Comments on work items, by a staff user or by the requester. shared ones
-- are shown to the requester; a requester's own are always shared. Erasing
-- keeps who and when and replaces the body with 'Erased': the body and the
-- erase time are the only columns the app may change.
CREATE TABLE work_item_comments (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    item_id uuid NOT NULL,
    author_user_id uuid REFERENCES users (id),
    author_kind text CHECK (author_kind IN ('customer', 'user')),
    author_id text CHECK (author_id ~ '^[A-Za-z0-9_-]{1,128}$'),
    body text NOT NULL CHECK (char_length(body) BETWEEN 1 AND 2000),
    shared boolean NOT NULL,
    erased_at timestamptz,
    synthetic boolean NOT NULL CHECK (synthetic),
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, item_id) REFERENCES work_items (tenant_id, id),
    CONSTRAINT work_item_comments_author CHECK (
        (author_user_id IS NOT NULL AND author_kind IS NULL AND author_id IS NULL)
        OR (author_user_id IS NULL AND author_kind IS NOT NULL AND author_id IS NOT NULL AND shared)),
    CONSTRAINT work_item_comments_erased CHECK (erased_at IS NULL OR body = 'Erased')
);

CREATE INDEX work_item_comments_item_idx ON work_item_comments (tenant_id, item_id, created_at);
CREATE INDEX work_item_comments_author_idx ON work_item_comments (tenant_id, author_kind, author_id) WHERE author_id IS NOT NULL;

ALTER TABLE work_item_comments ENABLE ROW LEVEL SECURITY;
ALTER TABLE work_item_comments FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON work_item_comments FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT ON work_item_comments TO newmill_app;
GRANT UPDATE (body, erased_at) ON work_item_comments TO newmill_app;
