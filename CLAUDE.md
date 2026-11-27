# newmill-platform: rules for any coder in this repo

Written by Keel [HIPAA Software lane], 2026-10-31, Work Order 000190. Nicky approves changes to this file by name.

What this is: the security core, plus plug-in modules later, for clinic software. One package for all customers. Go, PostgreSQL, a Wails desktop client.

## Rules
- Synthetic data only. Every person, email and record you create is fake, starts with "SYNTH", and carries synthetic = true. No real client, patient or staff data, ever.
- Never print, log, commit or echo a password, key, token, TOTP secret or connection string. Tests generate their own random values.
- Commit only on your own module branch, never on main; never push. The lane gates and merges to main.
- Dependencies: Go standard library first. The only outside Go modules are github.com/jackc/pgx/v5, golang.org/x/crypto, golang.org/x/term, github.com/wailsapp/wails/v3 (v3.0.0, the desktop client only; Nicky, 2026-11-05), github.com/go-webauthn/webauthn (v0.18.2, security-key login only; Nicky, 2026-11-19), golang.org/x/sys (v0.49.0, direct for the Windows service manager in cmd/server only; Nicky, 2026-11-20), rsc.io/qr (v0.2.0, the sign-up QR code in the desktop client only; Nicky, 2026-11-20) and github.com/pion/turn/v4 (v4.1.4, the telehealth TURN relay only; Nicky, 2026-11-20), already in go.mod with the indirect modules they bring. Never add one yourself: if a task truly needs another, edit go.mod, say why in your closing summary, and stop using it until the lane installs it.
- Never write your own cipher or hash. Use crypto/* and golang.org/x/crypto.
- PHI guard: logs carry allow-listed keys only; errors returned to clients carry a code, never data.
- Deny by default: any access not explicitly allowed is refused.
- Every new package has tests that pass with go test ./... and no database. Tests that need PostgreSQL skip with a clear message when NEWMILL_TEST_DB_DSN is not set.
- Gates for every task: gofmt -l . prints nothing; go vet ./... is clean; go build ./... and go test ./... pass.

## Build status
- Bootstrap: module newmill-platform, the three modules pinned in go.mod and go.sum, internal/deps holds blank imports so they stay pinned until real code uses them.
