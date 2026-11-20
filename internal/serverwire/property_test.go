package serverwire

import (
	"context"
	"testing"

	"newmill-platform/internal/modules/payments/processor"
	"newmill-platform/internal/modules/property/propapi"
	"newmill-platform/internal/server"
)

// The core accepts every property route: server.New panics on a pattern a
// module may not mount.
func TestPropertyRoutesMount(t *testing.T) {
	routes := propertyRoutes(propapi.Routes(nil))
	if len(routes) == 0 {
		t.Fatal("no routes")
	}
	server.New(server.Deps{Data: server.DataDeps{Modules: routes}})
}

func TestPropertyNeedsPoolAndSettings(t *testing.T) {
	if _, err := Property(nil, nil, nil); err == nil {
		t.Fatal("built without a pool")
	}
}

// Until a processor is chosen, every card call is refused.
func TestNoProcessorRefuses(t *testing.T) {
	var p processor.Processor = noProcessor{}
	if _, err := p.Charge(context.Background(), processor.ChargeRequest{}); err == nil {
		t.Error("charge accepted")
	}
	if _, err := p.Refund(context.Background(), processor.RefundRequest{}); err == nil {
		t.Error("refund accepted")
	}
}
