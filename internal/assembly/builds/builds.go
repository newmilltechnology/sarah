// Package builds lists every assembly once, for the tools and tests that
// go over all of them (the installer's tags helper, the assembly, setup
// and window tests), so a new build is added here and nowhere else in
// them. The server and setup still pick their one assembly by build tag.
package builds

import (
	"newmill-platform/internal/assembly/accounting"
	"newmill-platform/internal/assembly/allied"
	"newmill-platform/internal/assembly/autorepair"
	"newmill-platform/internal/assembly/clinic"
	"newmill-platform/internal/assembly/construction"
	"newmill-platform/internal/assembly/fitness"
	"newmill-platform/internal/assembly/homecare"
	"newmill-platform/internal/assembly/law"
	"newmill-platform/internal/assembly/medspa"
	"newmill-platform/internal/assembly/neutral"
	"newmill-platform/internal/assembly/nonprofit"
	"newmill-platform/internal/assembly/petcare"
	"newmill-platform/internal/assembly/property"
	"newmill-platform/internal/assembly/swimschool"
	"newmill-platform/internal/assembly/trades"
	"newmill-platform/internal/assembly/vet"
	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// Build is one assembly.
type Build struct {
	Name    string
	Modules func() []module.Module
	Profile func() build.Profile
	Full    func() bool
	Tags    func() []string
}

// All is every assembly, in build.All's order.
func All() []Build {
	return []Build{
		{"neutral", neutral.Modules, neutral.Profile, neutral.Full, neutral.Tags},
		{"clinic", clinic.Modules, clinic.Profile, clinic.Full, clinic.Tags},
		{"property", property.Modules, property.Profile, property.Full, property.Tags},
		{"construction", construction.Modules, construction.Profile, construction.Full, construction.Tags},
		{"swimschool", swimschool.Modules, swimschool.Profile, swimschool.Full, swimschool.Tags},
		{"allied", allied.Modules, allied.Profile, allied.Full, allied.Tags},
		{"accounting", accounting.Modules, accounting.Profile, accounting.Full, accounting.Tags},
		{"law", law.Modules, law.Profile, law.Full, law.Tags},
		{"medspa", medspa.Modules, medspa.Profile, medspa.Full, medspa.Tags},
		{"trades", trades.Modules, trades.Profile, trades.Full, trades.Tags},
		{"petcare", petcare.Modules, petcare.Profile, petcare.Full, petcare.Tags},
		{"fitness", fitness.Modules, fitness.Profile, fitness.Full, fitness.Tags},
		{"autorepair", autorepair.Modules, autorepair.Profile, autorepair.Full, autorepair.Tags},
		{"homecare", homecare.Modules, homecare.Profile, homecare.Full, homecare.Tags},
		{"vet", vet.Modules, vet.Profile, vet.Full, vet.Tags},
		{"nonprofit", nonprofit.Modules, nonprofit.Profile, nonprofit.Full, nonprofit.Tags},
	}
}

// Find is the assembly name; false for none.
func Find(name string) (Build, bool) {
	for _, b := range All() {
		if b.Name == name {
			return b, true
		}
	}
	return Build{}, false
}

// Names is every assembly's name, joined by sep.
func Names(sep string) string {
	out := ""
	for i, b := range All() {
		if i > 0 {
			out += sep
		}
		out += b.Name
	}
	return out
}
