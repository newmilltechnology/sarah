# newmill-platform

The security core, plus plug-in modules later, for clinic software. One package for all customers.

- Language: Go
- Database: PostgreSQL
- Desktop client: Wails (Windows client, WebView2 runtime)

## Synthetic data

All data in this repository is synthetic. Every person, email and record is fake, starts with "SYNTH", and carries `synthetic = true`. No real client, patient or staff data is used anywhere, ever.

## Packages

The core's packages:

- `internal/phiguard`
- `internal/audit`
- `internal/identity/password`
- `internal/identity/totp`
- `internal/identity/session`
- `internal/switches`
- `internal/config`
- `internal/devcert`
- `internal/migrate`
- `internal/tenancy`

Some of these arrive in parallel tasks; a package not yet present in the tree is expected, not missing.

## Running the tests

From the repo root:

```
go test ./...
```

Tests that need PostgreSQL skip with a clear message when `NEWMILL_TEST_DB_DSN` is not set; all other tests pass with no database.

See `docs/DEPENDENCIES.md` for the dependency register and `docs/ASVS-REGISTER.md` for the OWASP ASVS 5.0.0 register skeleton.
