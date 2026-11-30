// Package assembly holds what the assemblies share: the build tags an
// assembly's server and window are built with. Each assembly is its own
// package under internal/assembly (all, neutral, clinic, property),
// importing only the wiring of the modules it lists.
//
// The tag scheme, one for server and window: no tags builds everything,
// as for development and go test ./...; an assembly build sets "assembly",
// its own "a_<name>" tag, and one "m_<module>" tag per module it carries,
// server modules and window-only ones (scanning) alike.
package assembly

import (
	"sort"

	"newmill-platform/internal/module"
)

// Tags is the build tags of the assembly name (neutral, clinic or
// property) carrying mods and the window-only modules windowOnly: the
// assembly tags first, then the module tags, sorted.
func Tags(name string, mods []module.Module, windowOnly ...string) []string {
	var ms []string
	for _, m := range mods {
		ms = append(ms, "m_"+m.Name)
	}
	for _, w := range windowOnly {
		ms = append(ms, "m_"+w)
	}
	sort.Strings(ms)
	return append([]string{"assembly", "a_" + name}, ms...)
}
