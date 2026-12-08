// Package suitewords wires the suites' words (internal/modules/suitewords)
// into a build: in a suite that names its customers and appointments in
// its own words, it gives them to the customers registry and the
// scheduling layer at start; in a suite that offers a suite role
// (technician, attendant, trainer), it registers that role's customer
// grants; in any other build it does nothing.
package suitewords

import (
	"errors"

	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/modules/scheduling/schedapi"
	suitewordsm "newmill-platform/internal/modules/suitewords"
)

// Module is the suites' words.
func Module() module.Module {
	return module.Module{Name: suitewordsm.ModuleName, Requires: []string{"customers", "scheduling"},
		Data: func(c *module.Context) error {
			p, err := build.Parse(c.Server.Build)
			if err != nil {
				return nil
			}
			w, words := suitewordsm.For(p)
			grants := suitewordsm.Grants(p)
			if !words && len(grants) == 0 {
				return nil
			}
			reg, ok := module.Get[*custsvc.Registry](c, custsvc.ServiceRegistry)
			if !ok {
				return errors.New("suite words need the customers registry")
			}
			if len(grants) > 0 {
				if err := reg.AddPermissions(grants); err != nil {
					return errors.New("suite grants for customers")
				}
			}
			if !words {
				return nil
			}
			if err := reg.SetWords(w.Customer); err != nil {
				return errors.New("suite words for customers")
			}
			if layer, ok := module.Get[*schedapi.Layer](c, schedapi.ServiceLayer); ok {
				if err := layer.SetWords(w.Schedule); err != nil {
					return errors.New("suite words for scheduling")
				}
			}
			return nil
		}}
}
