// Package phiguard is the PHI guard for newmill-platform. It holds the field
// sensitivity classes and their registry, a log/slog handler that lets only
// allow-listed keys through, and client errors that carry a code, never data.
package phiguard

import "strconv"

// Class is the sensitivity class of a field, ordered from least to most
// restricted. A higher class demands more protection.
type Class int

const (
	// P0 is public or configuration data: safe to log or display as-is.
	P0 Class = iota
	// P1 is operational PHI: names, contact details, appointment times.
	P1
	// P2 is clinical PHI: diagnoses, treatment content.
	P2
	// P3 is psychotherapy notes, kept separately and most restricted.
	P3
)

// String returns the name of the class, such as "P2".
func (c Class) String() string {
	switch c {
	case P0:
		return "P0"
	case P1:
		return "P1"
	case P2:
		return "P2"
	case P3:
		return "P3"
	default:
		return "Class(" + strconv.Itoa(int(c)) + ")"
	}
}
