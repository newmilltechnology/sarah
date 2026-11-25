-- 18003: no foreign key crosses a module line. The clinical layer checks a
-- customer id through the customers module (custapi.Reader.Exists) before it
-- writes a note.
ALTER TABLE client_notes DROP CONSTRAINT client_notes_client_id_fkey;
