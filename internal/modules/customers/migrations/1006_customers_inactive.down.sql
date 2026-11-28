ALTER TABLE clients DROP COLUMN erased_at;
ALTER TABLE clients DROP CONSTRAINT clients_status_check;
ALTER TABLE clients NO FORCE ROW LEVEL SECURITY;
UPDATE clients SET status = 'discharged' WHERE status = 'inactive';
ALTER TABLE clients FORCE ROW LEVEL SECURITY;
ALTER TABLE clients ADD CONSTRAINT clients_status_check CHECK (status IN ('active', 'discharged', 'archived'));
