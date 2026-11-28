-- Reverses 0022: the customer sign-in tables go back to the resident
-- names and columns. Nothing is deleted: the rows of a live install ride
-- the rename back.
ALTER TABLE customer_codes RENAME COLUMN customer_id TO resident_id;
ALTER INDEX customer_codes_live RENAME TO resident_codes_live;
ALTER TABLE customer_codes RENAME TO resident_codes;

ALTER TABLE customer_sessions RENAME COLUMN customer_id TO resident_id;
ALTER TABLE customer_sessions RENAME TO resident_sessions;
