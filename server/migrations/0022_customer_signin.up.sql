-- 0022 customer sign-in (queue task 675: the core's neutral customer
-- portal, internal/customerweb, replaces internal/residentweb). Renames
-- the resident sign-in tables to the customer ones and the resident_id
-- column to customer_id in both. RLS, the tenant_isolation policies, the
-- indexes and the grants (select, insert, update; no delete) ride on the
-- renamed tables unchanged. No real data exists: the tables are dropped
-- empty and rebuilt empty by the down, and up, again.
ALTER TABLE resident_codes RENAME TO customer_codes;
ALTER TABLE customer_codes RENAME COLUMN resident_id TO customer_id;
ALTER INDEX resident_codes_live RENAME TO customer_codes_live;

ALTER TABLE resident_sessions RENAME TO customer_sessions;
ALTER TABLE customer_sessions RENAME COLUMN resident_id TO customer_id;
