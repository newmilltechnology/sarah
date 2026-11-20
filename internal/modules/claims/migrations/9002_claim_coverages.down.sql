REVOKE SELECT, INSERT, UPDATE ON claim_coverages FROM newmill_app;
DROP INDEX claim_coverages_tenant_client_idx;
DROP TABLE claim_coverages;
