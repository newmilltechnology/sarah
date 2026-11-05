REVOKE SELECT, INSERT, UPDATE ON appointments FROM newmill_app;
DROP INDEX appointments_tenant_clinician_starts_at_idx;
DROP TABLE appointments;
