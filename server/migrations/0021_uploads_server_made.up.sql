-- 0021: a file the server makes itself (a generated PDF, uploads Seal) has
-- no user behind it; its audit row names the system job instead.
ALTER TABLE uploads ALTER COLUMN created_by DROP NOT NULL;
