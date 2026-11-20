REVOKE SELECT, INSERT, UPDATE ON claim_inbox_cursors FROM newmill_app;
DROP TABLE claim_inbox_cursors;
REVOKE SELECT, INSERT, UPDATE ON claim_inbox FROM newmill_app;
DROP INDEX claim_inbox_pending_idx;
DROP TABLE claim_inbox;
