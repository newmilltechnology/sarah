-- Work items: tasks and work orders on any record of any module. owner_type
-- and owner_id name that record; the owning module checks it exists, and
-- there is no foreign key into its tables. The requester (a customer or a
-- staff user) is optional and checked the same way. Data class: the owner
-- type's, P0 to P2.
CREATE TABLE work_items (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    owner_type text NOT NULL CHECK (owner_type ~ '^[a-z][a-z0-9_]{0,30}(\.[a-z][a-z0-9_]{0,30})?$'),
    owner_id text NOT NULL CHECK (owner_id ~ '^[A-Za-z0-9_-]{1,128}$'),
    category text NOT NULL DEFAULT '' CHECK (category = '' OR category ~ '^[a-z][a-z0-9_]{0,39}$'),
    title text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 200),
    details text NOT NULL DEFAULT '' CHECK (char_length(details) <= 2000),
    priority text NOT NULL CHECK (priority IN ('low', 'normal', 'urgent')),
    emergency boolean NOT NULL DEFAULT false,
    status text NOT NULL CHECK (status IN ('pending', 'declined', 'open', 'scheduled', 'in_progress', 'done', 'cancelled')),
    due_at timestamptz,
    scheduled_for timestamptz,
    closed_at timestamptz,
    assignee_user_id uuid REFERENCES users (id),
    assignee_vendor_id uuid,
    requester_kind text CHECK (requester_kind IN ('customer', 'user')),
    requester_id text CHECK (requester_id ~ '^[A-Za-z0-9_-]{1,128}$'),
    decline_reason text CHECK (decline_reason IS NULL OR char_length(decline_reason) BETWEEN 1 AND 500),
    created_by uuid REFERENCES users (id),
    synthetic boolean NOT NULL CHECK (synthetic),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, assignee_vendor_id) REFERENCES vendors (tenant_id, id),
    CONSTRAINT work_items_scheduled_check CHECK ((status = 'scheduled') = (scheduled_for IS NOT NULL)),
    CONSTRAINT work_items_closed_check CHECK ((status IN ('declined', 'done', 'cancelled')) = (closed_at IS NOT NULL)),
    CONSTRAINT work_items_one_assignee CHECK (assignee_user_id IS NULL OR assignee_vendor_id IS NULL),
    CONSTRAINT work_items_pending_unassigned
        CHECK (status <> 'pending' OR (assignee_user_id IS NULL AND assignee_vendor_id IS NULL AND NOT emergency)),
    CONSTRAINT work_items_decline_reason CHECK ((status = 'declined') = (decline_reason IS NOT NULL)),
    CONSTRAINT work_items_requester CHECK ((requester_kind IS NULL) = (requester_id IS NULL))
);

CREATE INDEX work_items_status_idx ON work_items (tenant_id, status, created_at);
CREATE INDEX work_items_owner_idx ON work_items (tenant_id, owner_type, owner_id);
CREATE INDEX work_items_assignee_user_idx ON work_items (tenant_id, assignee_user_id) WHERE assignee_user_id IS NOT NULL;
CREATE INDEX work_items_assignee_vendor_idx ON work_items (tenant_id, assignee_vendor_id) WHERE assignee_vendor_id IS NOT NULL;
CREATE INDEX work_items_requester_idx ON work_items (tenant_id, requester_kind, requester_id) WHERE requester_id IS NOT NULL;
CREATE INDEX work_items_due_idx ON work_items (tenant_id, due_at)
    WHERE due_at IS NOT NULL AND status NOT IN ('declined', 'done', 'cancelled');

ALTER TABLE work_items ENABLE ROW LEVEL SECURITY;
ALTER TABLE work_items FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON work_items FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON work_items TO newmill_app;
