package portal

import (
	"context"
	"errors"

	"newmill-platform/internal/customerweb"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/portal/portalweb"
	"newmill-platform/internal/server"
)

// Pages is one module's part of the portal's public listener: the module
// publishes it in its own Data hook (Provide), and the portal's Start hook
// calls it once, when the listener is on. The portal's wiring names no
// module that contributes, so a build links only the modules it carries.
type Pages func(ctx context.Context, c *module.Context, in PagesIn) (PagesOut, error)

// PagesIn is what the portal hands each contribution.
type PagesIn struct {
	// PublicBaseURL is the listener's address as people reach it.
	PublicBaseURL string
	// Customer is the build's customer portal, nil when the build has
	// none; a contribution may add its account pages to it.
	Customer *customerweb.Portal
}

// PagesOut is what a contribution gives back: the sections mounted on
// the public listener, in order, and staff routes that ride with them.
type PagesOut struct {
	Sections []portalweb.Section
	Routes   []server.ModuleRoute
}

// The names contributions are published under. The portal calls those
// present in this order: video visits, then property (field pages, then
// account pages on the customer portal), then swim (a guardian's "My
// swimmers" page), then classes (booking a class). A new contributor
// adds its own line here.
const (
	ServicePagesVideoVisits = "portal.pages.videovisits"
	ServicePagesProperty    = "portal.pages.property"
	ServicePagesSwim        = "portal.pages.swim"
	ServicePagesClasses     = "portal.pages.classes"
)

var pagesOrder = []string{
	ServicePagesVideoVisits,
	ServicePagesProperty,
	ServicePagesSwim,
	ServicePagesClasses,
}

// Provide publishes a module's contribution under name.
func Provide(c *module.Context, name string, p Pages) error {
	if p == nil {
		return errors.New("portal: nil pages")
	}
	return c.Provide(name, p)
}

// contributions runs every published contribution in pagesOrder.
func contributions(ctx context.Context, c *module.Context, in PagesIn) ([]PagesOut, error) {
	var outs []PagesOut
	for _, name := range pagesOrder {
		p, ok := module.Get[Pages](c, name)
		if !ok {
			continue
		}
		out, err := p(ctx, c, in)
		if err != nil {
			return nil, err
		}
		outs = append(outs, out)
	}
	return outs, nil
}
