// Command devsetup prepares Nicky's machine for newmill-platform in one
// silent run: it creates the newmill_owner and newmill_app roles and the
// newmill_dev and newmill_test databases in the local PostgreSQL, applies
// the core migrations to newmill_dev, writes .env with freshly generated
// secrets (mode 0600) and a self-signed development certificate under
// dev/certs.
//
// It reads the PostgreSQL superuser name from standard input (empty means
// postgres) and then the superuser password with the echo off. Nothing it
// prints ever holds a password, key or connection string. It never alters or
// drops anything that already exists, and if creating the roles or databases,
// or anything after that, fails, it prints the IF EXISTS undo statements for
// Nicky to run as the superuser.
package main

import (
	"os"

	"golang.org/x/term"
)

func main() {
	readPass := func() ([]byte, error) { return term.ReadPassword(int(os.Stdin.Fd())) }
	if err := run(os.Stdin, os.Stdout, readPass, ".", &pgdb{}); err != nil {
		os.Exit(1)
	}
}
