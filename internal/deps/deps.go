// Package deps pins the outside Go modules the core is allowed to use,
// so go.mod and go.sum hold them before any package imports them.
// Remove an import here once a real package uses that module.
package deps

import (
	_ "github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/pgxpool"
	_ "golang.org/x/crypto/argon2"
	_ "golang.org/x/term"

	_ "github.com/go-webauthn/webauthn/protocol"
	_ "github.com/go-webauthn/webauthn/webauthn"

	// pion/turn v4.1.4: the telehealth TURN relay (Nicky, 2026-11-20).
	_ "github.com/pion/turn/v4"
)
