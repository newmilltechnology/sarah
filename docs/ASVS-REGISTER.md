# ASVS register

Follows OWASP ASVS 5.0.0. Target: Level 3 for the security core, Level 2 for modules. Requirement rows are added when the 5.0.0 CSV is read; none are filled from memory.

## Controls as built (2026-11-08)

| Control | File that holds it |
|---|---|
| Row-level security on every tenant table | `server/migrations/0002_users.up.sql`, `server/migrations/0003_care_team.up.sql`, `server/migrations/0004_sessions.up.sql`, `server/migrations/0005_audit_log.up.sql`, and the module migration files under `internal/modules/clientrecord/migrations/` and `internal/modules/scheduling/migrations/` |
| Argon2id password hashing | `internal/identity/password/password.go` |
| TOTP second step with replay refusal | `internal/identity/totp/totp.go` and `internal/server/server.go` |
| Session tokens: 32 random bytes, SHA-256 at rest, 15-minute idle, 12-hour absolute | `internal/identity/session/session.go` and `internal/identity/session/manager.go` |
| Uniform login failures with a dummy hash and a per clinic and email limit | `internal/server/server.go` |
| Audit hash chain per clinic | `internal/audit/audit.go` and `internal/audit/writer.go` |
| AES-256-GCM for stored secrets with per-row binding | `internal/fieldcrypt/fieldcrypt.go` |
| Log allow-list and code-only client errors | `internal/phiguard/handler.go` and `internal/phiguard/clienterror.go` |
| HTTPS on 127.0.0.1 with TLS 1.3 only | `cmd/server/main.go` |
| Synthetic-only data checks in the module stores | `internal/modules/clientrecord/validate.go`, `internal/modules/clientrecord/clientsvc/clientsvc.go` and `internal/modules/scheduling/schedsvc/schedsvc.go` |

## Open items

| Item | Status |
|---|---|
| Dev database connection on localhost runs without TLS (dev only); production requires TLS. | open |
| Login and MFA audit failure: a failed audit after a success logs the session out and answers 500; after a refusal it is logged and the 401 stands. Deliberate. | open |
| Login limiter is in memory, one server process only. | open |
