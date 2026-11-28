-- 1006: the neutral status "inactive" replaces "discharged" (a layer gives it
-- its own label), and erased_at marks a record whose personal data was erased.
-- 1004 and 1005 moved to the clinical layer (18001, 18002) and are not reused.
ALTER TABLE clients DROP CONSTRAINT clients_status_check;
-- The owner runs migrations; with RLS forced the update would need a tenant,
-- so it is lifted for this one statement and forced again at once.
ALTER TABLE clients NO FORCE ROW LEVEL SECURITY;
UPDATE clients SET status = 'inactive' WHERE status = 'discharged';
ALTER TABLE clients FORCE ROW LEVEL SECURITY;
ALTER TABLE clients ADD CONSTRAINT clients_status_check CHECK (status IN ('active', 'inactive', 'archived'));
ALTER TABLE clients ADD COLUMN erased_at timestamptz;
