// Package invoicing is the neutral quotes and invoices base module (plan v2,
// 2026-11-22; API v2 approved by core 2026-11-23).
//
// A quote has line items, is sent, then accepted or declined, and an
// accepted quote converts to a draft invoice. An invoice is numbered when it
// is issued, has a due date, and has a PDF stored through the documents
// module. Issuing posts one charge (kind "invoice") to the payments module;
// voiding voids that charge. Taking payments, refunds, write-offs and
// balances stay in payments, and prices come from the caller, never from
// this module. There are no industry words here.
//
// This package holds the value types and their rules only: no storage, no
// network. invsvc is the service, invpg its PostgreSQL store, invhttp the
// staff routes and invpdf the PDF writer.
package invoicing
