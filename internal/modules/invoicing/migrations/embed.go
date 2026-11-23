// Package migrations holds the invoicing module's numbered SQL migrations
// for PostgreSQL, embedded in FS for internal/migrate to read.
//
// This module owns versions 16001-16999 (core, 2026-11-23). The tables hold
// other modules' records by value only (customer, account, booking, the
// payments charge and the documents PDF): no foreign key crosses into
// another module.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
