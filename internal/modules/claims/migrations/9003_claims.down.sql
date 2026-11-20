REVOKE SELECT, INSERT, DELETE ON claim_lines FROM newmill_app;
REVOKE SELECT, INSERT, UPDATE ON claims FROM newmill_app;
DROP TABLE claim_lines;
DROP INDEX claims_tenant_client_idx;
DROP TABLE claims;
