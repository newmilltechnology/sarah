package videovisits

import (
	"context"

	"newmill-platform/internal/ids"
)

// P2PProvider is the provider for peer-to-peer visits (Work Order 000201,
// D2): video goes straight between the two people, so there is no outside
// room to create or close. It keeps no state and reaches no service.
type P2PProvider struct{}

// Name implements Provider.
func (P2PProvider) Name() string { return "p2p" }

// CreateRoom implements Provider. The room is the visit's own id.
func (P2PProvider) CreateRoom(ctx context.Context, tenantID, visitID string) (string, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(visitID) {
		return "", ErrRoomNotFound
	}
	return "p2p-" + visitID, nil
}

// CloseRoom implements Provider; there is nothing to close.
func (P2PProvider) CloseRoom(ctx context.Context, tenantID, room string) error { return nil }
