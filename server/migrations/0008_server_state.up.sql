ALTER TABLE users ADD COLUMN totp_last_step bigint NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN mfa_failures integer NOT NULL DEFAULT 0;
