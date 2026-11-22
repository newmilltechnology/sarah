package videovisits

import (
	"context"
	"errors"
	"sync"

	"newmill-platform/internal/ids"
)

// Provider is the only way this module reaches a video service. It is handed
// ids only, never a name, a contact detail or an appointment time. CreateRoom
// returns an opaque room id, stored as Visit.ProviderRoom.
type Provider interface {
	Name() string
	CreateRoom(ctx context.Context, tenantID, visitID string) (room string, err error)
	CloseRoom(ctx context.Context, tenantID, room string) error
}

// ErrRoomNotFound is returned for a room that is not open in that tenant.
var ErrRoomNotFound = errors.New("videovisits: room not found")

// FakeProvider is a Provider for tests. It is safe for concurrent use.
type FakeProvider struct {
	mu   sync.Mutex
	open map[string]map[string]bool // tenant -> room -> open
}

// NewFakeProvider returns an empty FakeProvider.
func NewFakeProvider() *FakeProvider {
	return &FakeProvider{open: map[string]map[string]bool{}}
}

// Name implements Provider.
func (f *FakeProvider) Name() string { return "fake" }

// CreateRoom implements Provider.
func (f *FakeProvider) CreateRoom(ctx context.Context, tenantID, visitID string) (string, error) {
	id, err := ids.NewUUID()
	if err != nil {
		return "", err
	}
	room := "fake-room-" + id
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.open == nil {
		f.open = map[string]map[string]bool{}
	}
	if f.open[tenantID] == nil {
		f.open[tenantID] = map[string]bool{}
	}
	f.open[tenantID][room] = true
	return room, nil
}

// CloseRoom implements Provider.
func (f *FakeProvider) CloseRoom(ctx context.Context, tenantID, room string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.open[tenantID][room] {
		return ErrRoomNotFound
	}
	delete(f.open[tenantID], room)
	return nil
}

// Open reports whether room is open in tenantID.
func (f *FakeProvider) Open(tenantID, room string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.open[tenantID][room]
}
