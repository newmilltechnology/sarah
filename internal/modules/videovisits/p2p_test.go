package videovisits

import (
	"context"
	"testing"
)

func TestP2PProvider(t *testing.T) {
	var p Provider = P2PProvider{}
	const tenant, visit = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	room, err := p.CreateRoom(context.Background(), tenant, visit)
	if err != nil || room != "p2p-"+visit || p.Name() != "p2p" {
		t.Fatalf("got %q %v", room, err)
	}
	if _, err := p.CreateRoom(context.Background(), tenant, "x"); err == nil {
		t.Fatal("bad visit id accepted")
	}
	if err := p.CloseRoom(context.Background(), tenant, room); err != nil {
		t.Fatal(err)
	}
}
