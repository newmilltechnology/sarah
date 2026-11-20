// Package payments is Bedstone's payments module: what a client owes
// (charges), what a client paid (payments and their refunds), the clinic's
// fee rules, and the field classes and manifest the module contract asks for.
//
// Money is held as int64 minor units (cents). Only USD is accepted for now.
//
// Privacy: this module never holds card data. Card numbers are typed into the
// processor's own hosted form and never reach Bedstone; the module keeps only
// an opaque payment-method token for the moment of a charge, the processor's
// reference for that charge, and amounts. No type here has a field for a card
// number, expiry or security code, and a test fails if one is added.
//
// A client is referred to only by ClientRef, the id of the client record, and
// an appointment only by AppointmentRef. Nothing here holds a name, a contact
// detail or clinical text.
//
// There is no database and no network access in this package.
package payments
