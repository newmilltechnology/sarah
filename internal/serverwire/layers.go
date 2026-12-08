package serverwire

import (
	"errors"

	"newmill-platform/internal/module"
)

// ErrLayersClash is CheckLayers' refusal: a build carries two industry
// layers over the one customers base, and each gives customers its own words
// and rules.
var ErrLayersClash = errors.New("serverwire: a build carries more than one industry layer; choose one")

// industryLayers are the modules that each make a build one industry's
// product (plan v2: one industry layer per build).
var industryLayers = []string{"clinical", "property", "construction", "swim"}

// CheckLayers refuses an assembly that carries more than one industry
// layer. It is not yet called at start-up: the all assembly, the
// development build, carries every layer.
func CheckLayers(mods []module.Module) error {
	n := 0
	for _, name := range industryLayers {
		if module.Has(mods, name) {
			n++
		}
	}
	if n > 1 {
		return ErrLayersClash
	}
	return nil
}
