-- 1007: the parts of a customer's name, for documents and claims that need
-- them apart. legal_name stays the name as a whole.
ALTER TABLE clients
    ADD COLUMN given_name text,
    ADD COLUMN middle_name text,
    ADD COLUMN family_name text,
    ADD COLUMN suffix text;
