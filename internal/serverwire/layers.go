package serverwire

import (
	"errors"

	"newmill-platform/internal/module"
)

// ErrLayersClash is CheckLayers' refusal: a build carries two industry
// layers over the one customers base, and each gives customers its own words
// and rules.
var ErrLayersClash = errors.New("serverwire: a build carries both the clinical and the property layer; choose one")

// CheckLayers refuses an assembly that carries both the clinical and the
// property modules (plan v2: one industry layer per build). It is not yet
// called at start-up: the all assembly, today's only full build, still
// carries both, so enforcing it waits on the clinic and property assemblies
// replacing it.
func CheckLayers(mods []module.Module) error {
	if module.Has(mods, "clinical") && module.Has(mods, "property") {
		return ErrLayersClash
	}
	return nil
}
