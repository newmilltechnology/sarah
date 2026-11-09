// Package schedwire holds only compile-time interface checks for the Scheduling
// module's wiring. Nothing here runs against a database and no production code
// imports this package. A build failure here means a store, the policy source or
// an interface changed shape.
package schedwire
