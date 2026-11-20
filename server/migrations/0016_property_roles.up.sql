-- 0016: the property build's staff roles, maintenance_tech and vendor
-- (Nicky, 2026-11-20). The core's policy denies them every core object;
-- the property module decides for its own.
ALTER TABLE users DROP CONSTRAINT users_role_check;
ALTER TABLE users ADD CONSTRAINT users_role_check
    CHECK (role IN ('admin', 'clinician', 'front_desk', 'maintenance_tech', 'vendor'));
