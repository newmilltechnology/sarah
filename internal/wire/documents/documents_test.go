package documents

import (
	"context"
	"crypto/rand"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/module"
	documentsm "newmill-platform/internal/modules/documents"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/server"
	"newmill-platform/internal/uploads"
)

// The documents module publishes its one service, mounts its routes and
// its upload kind, takes the upload path in its Jobs hook and freezes its
// owners there. No database: the hooks open no connection.
func TestDocumentsModuleHooks(t *testing.T) {
	if Module().Name != documentsm.Name {
		t.Fatal("documents module name")
	}
	deps := server.Deps{}
	c := &module.Context{Deps: &deps}
	m := Module()
	if err := m.Data(c); err != nil {
		t.Fatalf("Data: %v", err)
	}
	svc, ok := module.Get[*documentsm.Service](c, documentsm.ServiceName)
	if !ok || svc == nil {
		t.Fatal("service not published")
	}
	if len(deps.Data.Modules) != 4 || len(deps.Data.Uploads) != 1 || deps.Data.Uploads[0].Module != documentsm.Name {
		t.Fatalf("routes %d, kinds %d", len(deps.Data.Modules), len(deps.Data.Uploads))
	}
	ok2 := func(context.Context, authz.Actor, string) error { return nil }
	owner := documentsm.Owner{Type: "synth.record", Module: "synth", Class: phiguard.P1, MayRead: ok2, MayWrite: ok2,
		Exists: func(context.Context, string, string) error { return nil }}
	if err := svc.Owners().AddOwner(owner); err != nil {
		t.Fatalf("AddOwner before the jobs: %v", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	blobs, err := uploads.NewBlobs(t.TempDir(), key)
	if err != nil {
		t.Fatal(err)
	}
	files, err := uploads.New(uploads.NewMemoryStore(), blobs, audit.NewWriter(audit.NewMemoryStore()), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	final := deps
	final.Data.Files = files
	c.Deps = &final
	if jobs := m.Jobs(c); len(jobs) != 0 {
		t.Errorf("%d jobs", len(jobs))
	}
	owner.Type = "synth.late"
	if err := svc.Owners().AddOwner(owner); err == nil {
		t.Error("owners not frozen")
	}
}
