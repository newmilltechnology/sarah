package videovisits

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

const (
	tenantA = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	tenantB = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	visitA  = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
)

var _ Provider = (*FakeProvider)(nil)

func TestFakeProvider(t *testing.T) {
	ctx := context.Background()
	p := NewFakeProvider()
	if p.Name() != "fake" {
		t.Fatalf("Name = %q", p.Name())
	}
	room, err := p.CreateRoom(ctx, tenantA, visitA)
	if err != nil || !strings.HasPrefix(room, "fake-room-") {
		t.Fatalf("CreateRoom = %q, %v", room, err)
	}
	if !p.Open(tenantA, room) || p.Open(tenantB, room) {
		t.Fatal("room open in the wrong tenant")
	}
	if err := p.CloseRoom(ctx, tenantB, room); !errors.Is(err, ErrRoomNotFound) {
		t.Fatalf("close from another tenant: %v", err)
	}
	if err := p.CloseRoom(ctx, tenantA, room); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := p.CloseRoom(ctx, tenantA, room); !errors.Is(err, ErrRoomNotFound) {
		t.Fatalf("close twice: %v", err)
	}
	var zero FakeProvider
	if _, err := zero.CreateRoom(ctx, tenantA, visitA); err != nil {
		t.Fatalf("zero value CreateRoom: %v", err)
	}
}

func TestFakeProviderConcurrent(t *testing.T) {
	ctx := context.Background()
	p := NewFakeProvider()
	var wg sync.WaitGroup
	errs := make(chan error, 50)
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			room, err := p.CreateRoom(ctx, tenantA, visitA)
			if err != nil {
				errs <- err
				return
			}
			if err := p.CloseRoom(ctx, tenantA, room); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
