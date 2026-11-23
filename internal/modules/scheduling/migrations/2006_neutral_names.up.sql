-- Plan v2 step 4: scheduling is a neutral base module, so its tables and
-- columns take neutral names. No row changes. Row level security, the
-- tenant policy, grants, constraints and foreign keys follow a renamed
-- table or column on their own.
ALTER TABLE appointment_types RENAME TO bookable_types;

ALTER TABLE schedules RENAME COLUMN clinician_id TO staff_id;
ALTER TABLE availability_rules RENAME COLUMN clinician_id TO staff_id;
ALTER TABLE availability_exceptions RENAME COLUMN clinician_id TO staff_id;
ALTER TABLE appointments RENAME COLUMN clinician_id TO staff_id;
ALTER TABLE appointments RENAME COLUMN client_ref TO customer_ref;

ALTER INDEX appointments_tenant_clinician_starts_at_idx RENAME TO appointments_tenant_staff_starts_at_idx;
