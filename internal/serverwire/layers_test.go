package serverwire

import (
	"testing"

	"newmill-platform/internal/module"
)

// A build carrying both industry layers is refused; one layer, or none, is
// not. (The all assembly still carries both: see CheckLayers.)
func TestCheckLayers(t *testing.T) {
	customers := module.Module{Name: "customers"}
	clinical, property := module.Module{Name: "clinical"}, module.Module{Name: "property"}
	if err := CheckLayers([]module.Module{customers, clinical, property}); err != ErrLayersClash {
		t.Errorf("both layers = %v, want ErrLayersClash", err)
	}
	if err := CheckLayers([]module.Module{{Name: "construction"}, property}); err != ErrLayersClash {
		t.Errorf("construction and property = %v, want ErrLayersClash", err)
	}
	for _, mods := range [][]module.Module{{clinical}, {property}, {{Name: "construction"}}, nil} {
		if err := CheckLayers(mods); err != nil {
			t.Errorf("CheckLayers(%v) = %v", mods, err)
		}
	}
}
