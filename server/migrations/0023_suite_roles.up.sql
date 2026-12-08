-- 0023: the suites' staff roles (2026-12-08): instructor (swim school),
-- technician (trades, auto repair), attendant (pet care) and trainer
-- (fitness). The core's policy denies them every core object; each module
-- decides for its own.
ALTER TABLE users DROP CONSTRAINT users_role_check;
ALTER TABLE users ADD CONSTRAINT users_role_check
    CHECK (role IN ('admin', 'clinician', 'front_desk', 'maintenance_tech', 'vendor',
                    'instructor', 'technician', 'attendant', 'trainer'));
