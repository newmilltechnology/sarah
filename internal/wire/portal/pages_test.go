package portal

import (
	"context"
	"errors"
	"testing"

	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/portal/portalweb"
)

// Contributions run in pagesOrder whatever order modules published them
// in; one that is missing is skipped; one that refuses stops the rest.
func TestContributionsOrder(t *testing.T) {
	c := &module.Context{}
	var got []string
	mk := func(name string) Pages {
		return func(context.Context, *module.Context, PagesIn) (PagesOut, error) {
			got = append(got, name)
			return PagesOut{Sections: []portalweb.Section{{Prefix: "/portal/" + name + "/"}}}, nil
		}
	}
	if err := Provide(c, ServicePagesProperty, mk("property")); err != nil {
		t.Fatal(err)
	}
	if err := Provide(c, ServicePagesVideoVisits, mk("videovisits")); err != nil {
		t.Fatal(err)
	}
	outs, err := contributions(context.Background(), c, PagesIn{})
	if err != nil || len(outs) != 2 || len(got) != 2 || got[0] != "videovisits" || got[1] != "property" {
		t.Fatalf("order = %v, outs %d, %v", got, len(outs), err)
	}

	only := &module.Context{}
	if err := Provide(only, ServicePagesProperty, mk("property")); err != nil {
		t.Fatal(err)
	}
	if outs, err := contributions(context.Background(), only, PagesIn{}); err != nil || len(outs) != 1 {
		t.Fatalf("one contribution = %d, %v", len(outs), err)
	}

	bad := &module.Context{}
	called := false
	_ = Provide(bad, ServicePagesVideoVisits, func(context.Context, *module.Context, PagesIn) (PagesOut, error) {
		return PagesOut{}, errors.New("SYNTH refusal")
	})
	_ = Provide(bad, ServicePagesProperty, func(context.Context, *module.Context, PagesIn) (PagesOut, error) {
		called = true
		return PagesOut{}, nil
	})
	if _, err := contributions(context.Background(), bad, PagesIn{}); err == nil || called {
		t.Fatalf("a refusal did not stop the rest: %v, later called %v", err, called)
	}
	if Provide(&module.Context{}, ServicePagesProperty, nil) == nil {
		t.Fatal("nil pages accepted")
	}
}
