// Package acceptance holds the core server acceptance test. It runs the real
// HTTP server from internal/server over the real PostgreSQL stores the
// reception window will use: pgusers for the users, pgsession for the
// sessions and pgstore for the audit chain, on a schema built by
// internal/migrate from server/migrations.
//
// The test walks POST /v1/login, GET /v1/me, POST /v1/mfa/verify and
// POST /v1/logout the way the window uses them, then reads the clinic's
// audit chain back and checks that it verifies, that the walk is in it, and
// that no event field carries the test's email, password, TOTP code or
// session token. It also checks the login lockout window and that an unknown
// email and the real email are refused with byte-identical bodies.
//
// Every test here skips with a clear message when NEWMILL_TEST_DB_DSN is not
// set, so go test ./... passes with no database. Tests that need the
// database take the shared test lock, reset the schema, migrate it up and
// reset it again in cleanup. All data is synthetic: one clinic and one
// admin, both synthetic = true, created by the test itself, and every
// password, key, secret, code and token is generated at run time and never
// printed.
package acceptance
