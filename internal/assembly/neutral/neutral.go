// Package neutral is the assembly of the neutral build: the core alone,
// for now; the neutral base modules join it as they are split out
// (plan v2 steps 2 to 5). It lists no modules, so it imports no wiring
// package: a neutral server binary links no module's code at all, and
// its database gets core tables only.
package neutral

import (
	"newmill-platform/internal/module"
)

// Modules is the neutral build's modules: none, for now.
func Modules() []module.Module { return nil }
