GRANT SELECT, INSERT, UPDATE ON tenants, users, care_team, sessions TO newmill_app;
GRANT INSERT, SELECT ON audit_log TO newmill_app;
GRANT USAGE ON SEQUENCE audit_log_id_seq TO newmill_app;
