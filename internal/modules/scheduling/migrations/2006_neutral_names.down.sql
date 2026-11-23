ALTER INDEX appointments_tenant_staff_starts_at_idx RENAME TO appointments_tenant_clinician_starts_at_idx;

ALTER TABLE appointments RENAME COLUMN customer_ref TO client_ref;
ALTER TABLE appointments RENAME COLUMN staff_id TO clinician_id;
ALTER TABLE availability_exceptions RENAME COLUMN staff_id TO clinician_id;
ALTER TABLE availability_rules RENAME COLUMN staff_id TO clinician_id;
ALTER TABLE schedules RENAME COLUMN staff_id TO clinician_id;

ALTER TABLE bookable_types RENAME TO appointment_types;
