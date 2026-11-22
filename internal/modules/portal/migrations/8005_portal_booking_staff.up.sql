-- 8005 portal booking requests, neutral names (plan v2): the staff member a
-- request is with was clinician_id; it is staff_id, so the portal's base
-- tables carry no industry word. A rename only: no value changes.
ALTER TABLE portal_booking_requests RENAME COLUMN clinician_id TO staff_id;
ALTER TABLE portal_booking_requests RENAME CONSTRAINT portal_booking_requests_clinician_id_fkey TO portal_booking_requests_staff_id_fkey;
