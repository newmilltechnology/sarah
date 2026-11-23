// Package tasks is the neutral work-items base module: tasks and work
// orders that attach to any record of any module, are assigned to a staff
// member or an approved outside vendor, and move through one fixed status
// flow, with a priority, an emergency flag, due and scheduled times, and
// comments. Files attach through the documents module, owner type
// "tasks.item".
//
// Nothing here knows an industry. A layer (property, clinical) registers
// owner types with their categories, their access rules and the words its
// pages use; this package keeps the records and the rules every layer
// shares. A reference to another module's record is an id checked through
// that module's Owner functions, never a foreign key (core, 2026-11-23).
//
// Every record is synthetic until real data is allowed: Validate refuses a
// record whose Synthetic flag is false.
package tasks
