REVOKE USAGE ON SEQUENCE audit_log_id_seq FROM newmill_app;
REVOKE INSERT, SELECT ON audit_log FROM newmill_app;
REVOKE SELECT, INSERT, UPDATE ON tenants, users, care_team, sessions FROM newmill_app;
