package audit

import (
	"context"
	"testing"
	"time"
)

const (
	outboxTenant  = "7c7c7c7c-0000-4000-8000-000000000001"
	outboxTenantB = "7c7c7c7c-0000-4000-8000-000000000002"
	outboxMember  = "7c7c7c7c-0000-4000-8000-0000000000e1"
)

func outboxEvent(tenantID, objectID string) Event {
	return Event{TenantID: tenantID, Action: "SYNTH.action", ObjectType: "SYNTH-object", ObjectID: objectID,
		Outcome: "allowed", Source: "SYNTH-test", At: time.Date(2026, 11, 19, 9, 0, 0, 123456789, time.UTC)}
}

func TestRelayDeliversPendingInOrderOnce(t *testing.T) {
	ctx := context.Background()
	chain := NewMemoryStore()
	o := NewMemoryOutbox(chain)
	var activated []string
	o.OnActivate = func(tenantID, memberID string, e Event) { activated = append(activated, memberID) }
	o.Enqueue(outboxEvent(outboxTenant, "SYNTH-1"), outboxMember)
	o.Enqueue(outboxEvent(outboxTenantB, "SYNTH-b"), "")
	o.Enqueue(outboxEvent(outboxTenant, "SYNTH-2"), "")

	r := NewRelay(o)
	n, err := r.Run(ctx, outboxTenant)
	if err != nil || n != 2 {
		t.Fatalf("Run = %d, %v; want 2", n, err)
	}
	all, _ := chain.All(ctx, outboxTenant)
	if ok, bad := Verify(all); !ok {
		t.Fatalf("chain does not verify at %d", bad)
	}
	if len(all) != 2 || all[0].ObjectID != "SYNTH-1" || all[1].ObjectID != "SYNTH-2" {
		t.Fatalf("chain = %+v; want SYNTH-1 then SYNTH-2", all)
	}
	if all[0].At.Nanosecond()%1000 != 0 {
		t.Error("a delivered event kept sub-microsecond digits")
	}
	if len(activated) != 1 || activated[0] != outboxMember {
		t.Errorf("activated = %v; want the one member", activated)
	}
	if n, err := r.Run(ctx, outboxTenant); err != nil || n != 0 {
		t.Errorf("second Run = %d, %v; want 0", n, err)
	}
	if p, _ := o.Pending(ctx, outboxTenantB, 10); len(p) != 1 {
		t.Errorf("the other clinic's pending events = %d; want 1", len(p))
	}
}

func TestDeliverSkipsAnotherTenantsIDs(t *testing.T) {
	ctx := context.Background()
	chain := NewMemoryStore()
	o := NewMemoryOutbox(chain)
	id := o.Enqueue(outboxEvent(outboxTenant, "SYNTH-1"), "")
	if n, err := o.Deliver(ctx, outboxTenantB, []int64{id}); err != nil || n != 0 {
		t.Fatalf("Deliver from another clinic = %d, %v; want 0", n, err)
	}
	if all, _ := chain.All(ctx, outboxTenantB); len(all) != 0 {
		t.Fatal("the other clinic's chain received the event")
	}
	if n, err := o.Deliver(ctx, outboxTenant, []int64{id, id}); err != nil || n != 1 {
		t.Fatalf("Deliver = %d, %v; want 1", n, err)
	}
	if n, _ := o.Deliver(ctx, outboxTenant, []int64{id}); n != 0 {
		t.Errorf("Deliver twice = %d; want 0", n)
	}
}

func TestRelayWithoutOutboxFails(t *testing.T) {
	if _, err := NewRelay(nil).Run(context.Background(), outboxTenant); err == nil {
		t.Error("Run without an outbox succeeded")
	}
}

func TestPendingRespectsLimit(t *testing.T) {
	o := NewMemoryOutbox(NewMemoryStore())
	for i := 0; i < 5; i++ {
		o.Enqueue(outboxEvent(outboxTenant, "SYNTH"), "")
	}
	if p, _ := o.Pending(context.Background(), outboxTenant, 3); len(p) != 3 || p[0].ID != 1 || p[2].ID != 3 {
		t.Errorf("Pending limit 3 = %+v; want ids 1 to 3", p)
	}
}
