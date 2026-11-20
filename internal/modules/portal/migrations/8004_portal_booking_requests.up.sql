-- 8004 portal booking requests: the ask of a requester for a slot, pending until
-- staff confirm or decline it. The name and contact are sealed
-- with the field key (fieldcrypt). appointment_type_id names a Scheduling
-- appointment type, and appointment_id the appointment a confirmation
-- booked, by value only, with no foreign key into that module.
CREATE TABLE portal_booking_requests (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    clinician_id uuid NOT NULL REFERENCES users (id),
    appointment_type_id uuid NOT NULL,
    starts_at timestamptz NOT NULL,
    ends_at timestamptz NOT NULL,
    requester_name_enc bytea NOT NULL,
    requester_contact_enc bytea NOT NULL,
    status text NOT NULL CHECK (status IN ('pending', 'confirmed', 'declined')),
    created_at timestamptz NOT NULL,
    decided_by uuid REFERENCES users (id),
    decided_at timestamptz,
    appointment_id uuid,
    synthetic boolean NOT NULL,
    CHECK (ends_at > starts_at AND ends_at - starts_at <= interval '8 hours'),
    CONSTRAINT portal_booking_requests_decided CHECK ((status = 'pending') = (decided_by IS NULL AND decided_at IS NULL)),
    CONSTRAINT portal_booking_requests_booked CHECK ((status = 'confirmed') = (appointment_id IS NOT NULL))
);

CREATE INDEX portal_booking_requests_by_status ON portal_booking_requests (tenant_id, status, created_at);

ALTER TABLE portal_booking_requests ENABLE ROW LEVEL SECURITY;
ALTER TABLE portal_booking_requests FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON portal_booking_requests FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON portal_booking_requests TO newmill_app;
