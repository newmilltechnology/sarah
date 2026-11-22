// Package payments is the payments base module: what is owed (charges), what
// was paid (payments and their refunds), the fee rules for bookings, and the
// field classes and manifest the module contract asks for. It is neutral: it
// knows nothing of any one industry. An industry layer (a clinic's sessions,
// a property's rent) uses it through its own charge kinds and references.
//
// Who owes is named by reference only:
//   - CustomerRef, the id of a customer record (the person or organisation
//     served);
//   - AccountRef, the id of a record the charge is billed under, owned by the
//     calling module (a property lease, say), when the balance is kept per
//     account rather than per customer;
//   - BookingRef, the id of a booking (an appointment) a charge or payment is
//     for, when there is one.
//
// Every charge and payment names a customer, an account, or both. A balance
// is per account when there is one, else per customer. Nothing here holds a
// name, a contact detail or any industry's private text.
//
// Money is held as int64 minor units (cents). Only USD is accepted for now.
//
// Privacy: this module never holds card data. Card numbers are typed into the
// processor's own hosted form and never reach this platform; the module keeps
// only an opaque payment-method token for the moment of a charge, the
// processor's reference for that charge, and amounts. No type here has a
// field for a card number, expiry or security code, and a test fails if one
// is added.
//
// There is no database and no network access in this package.
package payments
