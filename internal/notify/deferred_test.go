package notify

import (
	"context"
	"errors"
	"sync"
	"testing"
)

func TestDeferredSender(t *testing.T) {
	ctx := context.Background()
	m := Message{TenantID: synthTenant, Channel: ChannelEmail, To: synthEmail, TemplateID: "test.reminder", RefID: synthAppt, Subject: "S", Body: "B"}
	var d DeferredSender
	if d.Ready() {
		t.Fatal("ready before Set")
	}
	if _, err := d.Send(ctx, m); !errors.Is(err, ErrSendFailed) {
		t.Fatalf("send before Set: %v", err)
	}
	if err := d.Set(nil); !errors.Is(err, ErrMissingDependency) {
		t.Fatal("nil sender must be refused")
	}
	fake := NewFakeSender()
	if err := d.Set(fake); err != nil {
		t.Fatal(err)
	}
	if err := d.Set(NewFakeSender()); !errors.Is(err, ErrMissingDependency) {
		t.Fatal("a second Set must be refused")
	}
	if _, err := d.Send(ctx, m); err != nil || len(fake.Sent()) != 1 || !d.Ready() {
		t.Fatalf("send after Set: %v", err)
	}
}

func TestDeferredSenderConcurrent(t *testing.T) {
	var d DeferredSender
	m := Message{TenantID: synthTenant, Channel: ChannelSMS, To: synthPhone, TemplateID: "test.reminder", RefID: synthAppt, Body: "B"}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = d.Send(context.Background(), m) }()
	}
	wg.Add(1)
	go func() { defer wg.Done(); _ = d.Set(NewFakeSender()) }()
	wg.Wait()
}

var _ Sender = (*DeferredSender)(nil)
