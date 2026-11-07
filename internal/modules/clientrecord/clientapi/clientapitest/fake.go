// Package clientapitest holds the in-memory Fake of clientapi.Reader used by
// tests of modules that read client records.
//
// The Fake touches no database, opens no network connection and calls no core
// package. It holds only synthetic data: every display name added must start
// with "SYNTH", and AddClient refuses a name that does not.
//
// Access is denied by default, the same way the real module denies: a client
// is visible to an actor only after GrantVisibility is called for that actor
// and that client, and a clinician is on a care team only after
// AddCareTeamLink is called. A client that is unknown, in another tenant or
// not granted to the actor yields clientapi.ErrNotFound from every method.
//
// A Fake is safe for concurrent use, and the zero value is ready to use.
package clientapitest

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/clientrecord/clientapi"
)

// ErrNotSynthetic means a display name did not start with "SYNTH". Only
// synthetic data may enter the Fake.
var ErrNotSynthetic = errors.New(`clientapitest: display name must start with "SYNTH"`)

// ErrMissingID means a required tenant, user, clinician or client id was
// empty.
var ErrMissingID = errors.New("clientapitest: required id is empty")

// syntheticPrefix is the prefix every display name in the Fake carries.
const syntheticPrefix = "SYNTH"

// Seeded ids. Seed places three synthetic clients in one synthetic tenant and
// always uses these fixed uuid strings.
const (
	SeedTenantID      = "0b7e1c9a-9d2f-4c6e-8a3b-5f0d1e2c3a40"
	SeedClientAveryID = "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c01"
	SeedClientBriarID = "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c02"
	SeedClientCorinID = "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c03"
	seedClientAvery   = "SYNTH Client Avery"
	seedClientBriar   = "SYNTH Client Briar"
	seedClientCorin   = "SYNTH Client Corin"
)

// clientKey, teamKey and grantKey are the composite keys the Fake indexes by.
type clientKey struct {
	tenantID string
	clientID string
}

type teamKey struct {
	tenantID    string
	clinicianID string
	clientID    string
}

type grantKey struct {
	tenantID string
	userID   string
	clientID string
}

// record is what the Fake stores per client.
type record struct {
	displayName string
	status      clientapi.Status
	channels    []clientapi.Channel
}

// Fake is an in-memory clientapi.Reader for tests.
type Fake struct {
	mu       sync.RWMutex
	clients  map[clientKey]record
	careTeam map[teamKey]bool
	grants   map[grantKey]bool
}

// NewFake returns an empty Fake.
func NewFake() *Fake {
	return &Fake{
		clients:  make(map[clientKey]record),
		careTeam: make(map[teamKey]bool),
		grants:   make(map[grantKey]bool),
	}
}

// ensureLocked allocates the maps on first use. Callers hold the write lock.
func (f *Fake) ensureLocked() {
	if f.clients == nil {
		f.clients = make(map[clientKey]record)
	}
	if f.careTeam == nil {
		f.careTeam = make(map[teamKey]bool)
	}
	if f.grants == nil {
		f.grants = make(map[grantKey]bool)
	}
}

// AddClient stores a client in tenantID with the given display name, status
// and reminder channels. An empty tenantID or clientID returns ErrMissingID
// and nothing is stored. The display name must start with "SYNTH" or
// ErrNotSynthetic is returned and nothing is stored. Adding a client that is
// already there replaces it. Adding grants nobody visibility: call
// GrantVisibility for that.
func (f *Fake) AddClient(tenantID, clientID, displayName string, status clientapi.Status, channels ...clientapi.Channel) error {
	if tenantID == "" || clientID == "" {
		return ErrMissingID
	}
	if !strings.HasPrefix(displayName, syntheticPrefix) {
		return ErrNotSynthetic
	}
	stored := make([]clientapi.Channel, len(channels))
	copy(stored, channels)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureLocked()
	f.clients[clientKey{tenantID: tenantID, clientID: clientID}] = record{
		displayName: displayName,
		status:      status,
		channels:    stored,
	}
	return nil
}

// AddCareTeamLink records that clinicianID is on the care team of clientID in
// tenantID.
func (f *Fake) AddCareTeamLink(tenantID, clinicianID, clientID string) error {
	if tenantID == "" || clinicianID == "" || clientID == "" {
		return ErrMissingID
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureLocked()
	f.careTeam[teamKey{tenantID: tenantID, clinicianID: clinicianID, clientID: clientID}] = true
	return nil
}

// GrantVisibility lets actor see clientID in tenantID. Granting is by user id:
// an actor with an empty UserID sees nothing, and Role is not consulted.
func (f *Fake) GrantVisibility(tenantID string, actor authz.Actor, clientID string) error {
	if tenantID == "" || actor.UserID == "" || clientID == "" {
		return ErrMissingID
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureLocked()
	f.grants[grantKey{tenantID: tenantID, userID: actor.UserID, clientID: clientID}] = true
	return nil
}

// Seed adds the three synthetic clients below to one synthetic tenant,
// SeedTenantID, under the fixed uuids SeedClientAveryID,
// SeedClientBriarID and SeedClientCorinID:
//
//	"SYNTH Client Avery" - active, email and sms
//	"SYNTH Client Briar" - discharged, email
//	"SYNTH Client Corin" - archived, no channels
//
// Seed grants no visibility and links no care team, so every read of a seeded
// client is refused until a test grants it.
func (f *Fake) Seed() error {
	seeded := []struct {
		id          string
		displayName string
		status      clientapi.Status
		channels    []clientapi.Channel
	}{
		{SeedClientAveryID, seedClientAvery, clientapi.StatusActive, []clientapi.Channel{clientapi.ChannelEmail, clientapi.ChannelSMS}},
		{SeedClientBriarID, seedClientBriar, clientapi.StatusDischarged, []clientapi.Channel{clientapi.ChannelEmail}},
		{SeedClientCorinID, seedClientCorin, clientapi.StatusArchived, nil},
	}
	for _, c := range seeded {
		if err := f.AddClient(SeedTenantID, c.id, c.displayName, c.status, c.channels...); err != nil {
			return err
		}
	}
	return nil
}

// visibleLocked reports whether the client exists in the tenant and the actor
// may see it. Callers hold at least the read lock. A nil map reads as empty,
// so the zero value denies.
func (f *Fake) visibleLocked(tenantID string, actor authz.Actor, clientID string) bool {
	if actor.UserID == "" {
		return false
	}
	if _, ok := f.clients[clientKey{tenantID: tenantID, clientID: clientID}]; !ok {
		return false
	}
	return f.grants[grantKey{tenantID: tenantID, userID: actor.UserID, clientID: clientID}]
}

// GetClientSummary returns the summary of a visible client. An unknown client
// and a client the actor may not see both return clientapi.ErrNotFound.
func (f *Fake) GetClientSummary(ctx context.Context, tenantID string, actor authz.Actor, clientID string) (clientapi.ClientSummary, error) {
	_ = ctx
	f.mu.RLock()
	defer f.mu.RUnlock()
	if !f.visibleLocked(tenantID, actor, clientID) {
		return clientapi.ClientSummary{}, clientapi.ErrNotFound
	}
	c := f.clients[clientKey{tenantID: tenantID, clientID: clientID}]
	return clientapi.ClientSummary{ID: clientID, DisplayName: c.displayName, Status: c.status}, nil
}

// ListClientSummaries returns the summaries of the clients in tenantID that the
// actor may see, sorted by display name and then id. It applies the same
// visibility rules as GetClientSummary: an actor with no user id sees nothing,
// a client without an explicit grant is left out, and a client in another tenant
// is not returned. An empty result is an empty slice, not a nil one.
func (f *Fake) ListClientSummaries(ctx context.Context, tenantID string, actor authz.Actor) ([]clientapi.ClientSummary, error) {
	_ = ctx
	f.mu.RLock()
	defer f.mu.RUnlock()

	out := make([]clientapi.ClientSummary, 0)
	for key, c := range f.clients {
		if key.tenantID != tenantID {
			continue
		}
		if !f.visibleLocked(tenantID, actor, key.clientID) {
			continue
		}
		out = append(out, clientapi.ClientSummary{ID: key.clientID, DisplayName: c.displayName, Status: c.status})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DisplayName != out[j].DisplayName {
			return out[i].DisplayName < out[j].DisplayName
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// ReminderChannels returns the channels of a visible client. The result holds
// channel kinds only, never an address, and is empty when the client has no
// reminders.
func (f *Fake) ReminderChannels(ctx context.Context, tenantID string, actor authz.Actor, clientID string) ([]clientapi.Channel, error) {
	_ = ctx
	f.mu.RLock()
	defer f.mu.RUnlock()
	if !f.visibleLocked(tenantID, actor, clientID) {
		return nil, clientapi.ErrNotFound
	}
	c := f.clients[clientKey{tenantID: tenantID, clientID: clientID}]
	out := make([]clientapi.Channel, len(c.channels))
	copy(out, c.channels)
	return out, nil
}

// IsOnCareTeam reports whether clinicianID is on the care team of a client the
// actor may see. An unknown client and a client the actor may not see both
// return clientapi.ErrNotFound.
func (f *Fake) IsOnCareTeam(ctx context.Context, tenantID string, actor authz.Actor, clinicianID, clientID string) (bool, error) {
	_ = ctx
	f.mu.RLock()
	defer f.mu.RUnlock()
	if !f.visibleLocked(tenantID, actor, clientID) {
		return false, clientapi.ErrNotFound
	}
	return f.careTeam[teamKey{tenantID: tenantID, clinicianID: clinicianID, clientID: clientID}], nil
}
