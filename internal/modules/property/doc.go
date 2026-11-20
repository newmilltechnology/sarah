// Package property is Bedstone's property management module, for a
// customer business that rents out homes or commercial space: properties and
// their units, residents, leases, the rent ledger, maintenance requests and
// documents, with the field classes, manifest and settings the module
// contract asks for.
//
// Words: the core's "tenant" is the customer business (every tenant_id). The
// person who rents is a Resident here, never a tenant, so the two cannot be
// confused. A repair job is a maintenance Request.
//
// Money reuses the payments module's Money (int64 cents, USD only), and card
// payments go through the payments module's processor interface, so the
// product has one card boundary. No card data is ever held.
//
// Synthetic data only (Synthetic-Data Rule v1): every record's Validate
// refuses Synthetic false in this version.
//
// There is no database and no network access in this package.
package property
