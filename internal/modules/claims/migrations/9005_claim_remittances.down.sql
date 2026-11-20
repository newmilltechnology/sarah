REVOKE SELECT, INSERT ON claim_remittances FROM newmill_app;
DROP INDEX claim_remittances_tenant_claim_idx;
DROP TABLE claim_remittances;
