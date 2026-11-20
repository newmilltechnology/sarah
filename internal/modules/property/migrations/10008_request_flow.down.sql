-- Back to the first request flow. Requests pending or declined have no
-- place in it and are removed (synthetic only). The delete spans every
-- tenant, so row-level security is lifted for the owner just for it.
ALTER TABLE property_requests NO FORCE ROW LEVEL SECURITY;
DELETE FROM property_requests WHERE status IN ('pending', 'declined');
ALTER TABLE property_requests FORCE ROW LEVEL SECURITY;

DROP INDEX IF EXISTS property_requests_assignee_vendor_idx;
DROP INDEX IF EXISTS property_requests_assignee_user_idx;

ALTER TABLE property_requests
    DROP CONSTRAINT property_requests_decline_reason,
    DROP CONSTRAINT property_requests_pending_unassigned,
    DROP CONSTRAINT property_requests_one_assignee,
    DROP CONSTRAINT property_requests_closed_check,
    DROP CONSTRAINT property_requests_status_check,
    DROP CONSTRAINT property_requests_vendor_fk,
    DROP CONSTRAINT property_requests_user_fk,
    DROP COLUMN decline_reason,
    DROP COLUMN assignee_vendor_id,
    DROP COLUMN assignee_user_id,
    DROP COLUMN emergency,
    ADD CONSTRAINT property_requests_status_check
        CHECK (status IN ('open', 'scheduled', 'in_progress', 'done', 'cancelled')),
    ADD CONSTRAINT property_requests_check1
        CHECK ((status IN ('done', 'cancelled')) = (closed_at IS NOT NULL));
