package property

import (
	"bytes"
	"context"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/payments/processor"
	"newmill-platform/internal/modules/property/propapi"
	"newmill-platform/internal/modules/property/propsvc"
	"newmill-platform/internal/server"
	"newmill-platform/internal/uploads"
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
	if _, _, err := Routes(nil, nil, nil, nil); err == nil {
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

// The property kinds are valid for the core's upload path, and the routes
// and the upload route mount together.
func TestPropertyUploadKindsRegister(t *testing.T) {
	svc, err := propsvc.NewService(propsvc.NewMemoryStore(), nil, audit.NewWriter(audit.NewMemoryStore()), noProcessor{}, propertyConfig{}, time.Now)
	if err == nil {
		t.Fatal("built without policies")
	}
	svc, err = propsvc.NewService(propsvc.NewMemoryStore(), stubPolicies{}, audit.NewWriter(audit.NewMemoryStore()), noProcessor{}, propertyConfig{}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	blobs, err := uploads.NewBlobs(t.TempDir(), bytes.Repeat([]byte{0x5a}, 32)) // a synthetic test key
	if err != nil {
		t.Fatal(err)
	}
	files, err := uploads.New(uploads.NewMemoryStore(), blobs, audit.NewWriter(audit.NewMemoryStore()), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	kinds := svc.UploadKinds()
	if len(kinds) != 3 {
		t.Fatalf("%d kinds", len(kinds))
	}
	server.New(server.Deps{Data: server.DataDeps{Modules: propertyRoutes(propapi.Routes(svc)), Files: files, Uploads: kinds}})
}

type stubPolicies struct{}

func (stubPolicies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{}, nil
}
