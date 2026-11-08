// Package clientint holds the Client Record module's end-to-end tests and no
// production code.
//
// The tests here prove the whole patient record stack works together on a real
// PostgreSQL database: the client store (clientpg), the core authorization
// policy (authz over pgpolicy), the core audit chain (audit over pgstore) and
// the client service (clientsvc) are wired together over one pool, against the
// merged core and module migrations, and driven end to end for tenant
// isolation, care-team visibility, the archive lifecycle and the audit chain.
//
// These are integration tests: they run only when NEWMILL_TEST_DB_DSN is set and
// the newmill_owner and newmill_app roles exist, and they skip with a clear
// message otherwise. Synthetic data only, per the project's Synthetic-Data Rule
// v1. There is no production code in this package.
package clientint
