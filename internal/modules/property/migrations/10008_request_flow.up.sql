-- Request flow v2: waiting for approval, declined with a reason, the
-- emergency flag, and the one assigned (a staff user or an approved
-- vendor). Existing requests keep their status.
ALTER TABLE property_requests DROP CONSTRAINT property_requests_status_check;
ALTER TABLE property_requests DROP CONSTRAINT property_requests_check1;

ALTER TABLE property_requests
    ADD COLUMN emergency boolean NOT NULL DEFAULT false,
    ADD COLUMN assignee_user_id uuid,
    ADD COLUMN assignee_vendor_id uuid,
    ADD COLUMN decline_reason text CHECK (decline_reason IS NULL OR char_length(decline_reason) BETWEEN 1 AND 500),
    ADD CONSTRAINT property_requests_status_check
        CHECK (status IN ('pending', 'declined', 'open', 'scheduled', 'in_progress', 'done', 'cancelled')),
    ADD CONSTRAINT property_requests_closed_check
        CHECK ((status IN ('declined', 'done', 'cancelled')) = (closed_at IS NOT NULL)),
    ADD CONSTRAINT property_requests_one_assignee CHECK (assignee_user_id IS NULL OR assignee_vendor_id IS NULL),
    ADD CONSTRAINT property_requests_pending_unassigned
        CHECK (status <> 'pending' OR (assignee_user_id IS NULL AND assignee_vendor_id IS NULL AND NOT emergency)),
    ADD CONSTRAINT property_requests_decline_reason CHECK ((status = 'declined') = (decline_reason IS NOT NULL));

-- The new columns are empty on every existing row, so the keys are added
-- NOT VALID: checking old rows would run under row-level security, which
-- a migration has no tenant for. New and changed rows are checked.
ALTER TABLE property_requests
    ADD CONSTRAINT property_requests_user_fk FOREIGN KEY (assignee_user_id) REFERENCES users (id) NOT VALID,
    ADD CONSTRAINT property_requests_vendor_fk FOREIGN KEY (tenant_id, assignee_vendor_id) REFERENCES property_vendors (tenant_id, id) NOT VALID;

CREATE INDEX property_requests_assignee_user_idx ON property_requests (tenant_id, assignee_user_id) WHERE assignee_user_id IS NOT NULL;
CREATE INDEX property_requests_assignee_vendor_idx ON property_requests (tenant_id, assignee_vendor_id) WHERE assignee_vendor_id IS NOT NULL;
